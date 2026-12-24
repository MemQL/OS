// Package apistream reaches the MemQL API at its web address: the messages of
// the API's gRPC stream, over a web socket. It takes the way a browser takes,
// so a tool needs no address of its own at an instance.
package apistream

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/core/grpclimits"
	"github.com/MemQL/Engine/core/publicerror"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"nhooyr.io/websocket"
)

// openingTime is how long the API has to open a stream and greet.
var openingTime = 15 * time.Second

// endingTime is how long an end is waited for: by the client that ends the
// stream, for the API to answer, and by a sender, for the reader to hear why
// the API ended it.
const endingTime = time.Second

// maxText is how long the text of one message may be. The API measures the
// message itself, as protobuf, and keeps it to grpclimits.MaxMessageBytes. The
// web socket carries it as JSON, where one byte can take six.
var maxText int64 = 6 * grpclimits.MaxMessageBytes

// Options are what a stream is opened with.
type Options struct {
	// Token is the access token of whoever the stream belongs to.
	Token string
	// RootCAs vouch for the API's certificate; nil is this computer's own list.
	RootCAs *x509.CertPool
	// Logger hears of the stream's opening and end; nil is nobody.
	Logger *slog.Logger
}

// Refusal is an answer of the API that opened no stream.
type Refusal struct {
	Status    int    // the answer's HTTP status
	Code      string // the API's word for the reason, "" without one
	Reference string // what an administrator finds it by, "" without one
}

// Error says of a failure on the API's side that it is one: it is no verdict
// on who asked.
func (r *Refusal) Error() string {
	said := "HTTP " + strconv.Itoa(r.Status)
	for _, part := range []string{r.Code, r.Reference} {
		if part != "" {
			said += ", " + part
		}
	}
	switch {
	case r.Status >= http.StatusInternalServerError:
		return "the API could not open a connection just now (" + said + "); try again"
	case r.Status == http.StatusUnauthorized || r.Status == http.StatusForbidden:
		return "the API refused the connection (" + said + ")"
	}
	return "the API opened no connection (" + said + ")"
}

// Closed is how a stream ended that the API closed with a code or a reason of
// its own. The reason can be a reference an administrator finds the end by.
type Closed struct {
	Code   int
	Reason string
}

func (c *Closed) Error() string {
	if c.Reason == "" {
		return fmt.Sprintf("the API closed the connection (%d)", c.Code)
	}
	return fmt.Sprintf("the API closed the connection (%d: %q)", c.Code, c.Reason)
}

// Dial opens a stream at the API's address, wss://HOST, and waits for the
// API's hello. The API sends the client's own hello itself, so the first
// message sent here is the first request. The stream lives as long as ctx, and
// CloseSend ends all of it: a web socket has no half to close.
//
// ws://HOST is taken for this computer alone, where no network carries the
// token.
func Dial(ctx context.Context, address string, opts Options) (memqlv1.MemqlService_StreamClient, error) {
	target, err := webSocket(address, opts.RootCAs)
	if err != nil {
		return nil, err
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	opening, cancel := context.WithTimeout(ctx, openingTime)
	defer cancel()
	conn, hello, err := connect(opening, target, opts)
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case opening.Err() != nil:
		return nil, fmt.Errorf("the API did not answer within %s", openingTime)
	default:
		return nil, err
	}
	logger.Info("connected to the API", "address", address, "node", hello.GetNodeId(), "version", hello.GetEngineVersion())
	s := &stream{conn: conn, logger: logger}
	s.ctx, s.cut = context.WithCancel(ctx)
	context.AfterFunc(s.ctx, func() { conn.CloseNow() })
	return &grpc.GenericClientStream[memqlv1.MemqlClientMessage, memqlv1.MemqlServerMessage]{ClientStream: s}, nil
}

// webSocket is where an API takes the web socket.
func webSocket(address string, roots *x509.CertPool) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || strings.TrimSuffix(address, "/") != u.Scheme+"://"+u.Host {
		return "", errors.New("the API's web address must be wss://HOST")
	}
	switch host := u.Hostname(); {
	case u.Scheme == "wss":
	case u.Scheme != "ws":
		return "", errors.New("the API's web address must be wss://HOST")
	case host != "localhost" && !net.ParseIP(host).IsLoopback():
		return "", errors.New("the API's web address must be wss://HOST; ws:// is for this computer alone")
	case roots != nil:
		return "", errors.New("a list of certificates needs a wss:// address")
	}
	return u.Scheme + "://" + u.Host + "/memql/ws", nil
}

// connect opens the web socket and reads the API's hello. The token goes to
// this one address: an answer that sends on is a refusal like any other.
func connect(ctx context.Context, target string, opts Options) (*websocket.Conn, *memqlv1.ServerHello, error) {
	transport := &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: opts.RootCAs},
	}
	defer transport.CloseIdleConnections()
	conn, answer, err := websocket.Dial(ctx, target, &websocket.DialOptions{
		HTTPClient: &http.Client{
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		HTTPHeader: http.Header{"Authorization": {"Bearer " + opts.Token}},
	})
	if err != nil {
		if answer != nil && answer.StatusCode != http.StatusSwitchingProtocols {
			return nil, nil, refusal(answer)
		}
		if sent := (*url.Error)(nil); errors.As(err, &sent) {
			err = sent.Err
		}
		return nil, nil, fmt.Errorf("the API cannot be reached: %w", err)
	}
	// receive keeps to the limit, and says so when an answer is over it.
	conn.SetReadLimit(-1)
	var first memqlv1.MemqlServerMessage
	err = receive(ctx, conn, &first)
	if err == io.EOF {
		err = &Closed{Code: int(websocket.StatusNormalClosure)}
	}
	if err == nil && first.GetServerHello() == nil {
		err = errors.New("the server at this address does not greet as the API does")
	}
	if err != nil {
		conn.CloseNow()
		return nil, nil, err
	}
	return conn, first.GetServerHello(), nil
}

var word = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// refusal reads the API's answer to an opening. Only a word and a reference of
// the API's own form are taken from it: the answer can be anybody's.
func refusal(answer *http.Response) *Refusal {
	r := &Refusal{Status: answer.StatusCode}
	var said struct {
		Code      string `json:"code"`
		Reference string `json:"error_id"`
	}
	if json.NewDecoder(answer.Body).Decode(&said) != nil {
		return r
	}
	if word.MatchString(said.Code) {
		r.Code = said.Code
	}
	if publicerror.IsRef(said.Reference) {
		r.Reference = said.Reference
	}
	return r
}

// receive reads one message of the API, up to the size the API itself keeps
// to. A message that cannot be read is not repeated in the error: it can hold
// what only the person may see. It can also be the start of one, because the
// web socket's library takes some cuts of the connection for a message's end.
func receive(ctx context.Context, conn *websocket.Conn, into proto.Message) error {
	_, r, err := conn.Reader(ctx)
	var text []byte
	if err == nil {
		text, err = io.ReadAll(io.LimitReader(r, maxText+1))
	}
	var closed websocket.CloseError
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &closed):
		if closed.Code == websocket.StatusNormalClosure && closed.Reason == "" {
			return io.EOF
		}
		return &Closed{Code: int(closed.Code), Reason: closed.Reason}
	default:
		return broke(err)
	}
	switch {
	case int64(len(text)) > maxText:
		return fmt.Errorf("the API's answer is over %d MiB of text", maxText>>20)
	case (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(text, into) != nil:
		return errors.New("the API's answer did not arrive whole, or it cannot be read")
	case proto.Size(into) > grpclimits.MaxMessageBytes:
		return fmt.Errorf("the API's answer is over %d MiB", grpclimits.MaxMessageBytes>>20)
	}
	return nil
}

// broke is a connection that ended without a word of the API, with its cause
// in place of the steps that met it.
func broke(err error) error {
	for next := err; next != nil; next = errors.Unwrap(next) {
		err = next
	}
	return fmt.Errorf("the connection to the API broke: %v", err)
}

// stream is the API's web socket as a client's side of a gRPC stream.
type stream struct {
	ctx    context.Context    // ends with the stream
	cut    context.CancelFunc // ends ctx, and with it the connection
	conn   *websocket.Conn
	logger *slog.Logger

	mu    sync.Mutex
	ended error // how the stream ended, nil while it lasts
}

func (s *stream) Context() context.Context     { return s.ctx }
func (s *stream) Header() (metadata.MD, error) { return nil, nil }
func (s *stream) Trailer() metadata.MD         { return nil }

func (s *stream) end() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended
}

// finish takes note of how the stream ended and answers what holds: the first
// end is the one with the reason, what follows only finds it closed.
func (s *stream) finish(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended == nil {
		s.ended = err
		s.logger.Info("the stream to the API ended", "error", err)
	}
	return s.ended
}

func (s *stream) RecvMsg(m any) error {
	if err := s.end(); err != nil {
		return err
	}
	if err := receive(s.ctx, s.conn, m.(proto.Message)); err != nil {
		defer s.cut() // once the reason is noted, for whoever sends meanwhile
		return s.finish(err)
	}
	return nil
}

// SendMsg sends a message. One that cannot go because the stream is over is
// answered with how it ended, as far as that is known.
func (s *stream) SendMsg(m any) error {
	if err := s.end(); err != nil {
		return err
	}
	data, err := proto.Marshal(m.(proto.Message))
	if err != nil {
		return err
	}
	if err = s.conn.Write(s.ctx, websocket.MessageBinary, data); err == nil {
		return nil
	}
	// The API's reason goes to the reader, who may be about to hear it.
	select {
	case <-s.ctx.Done():
	case <-time.After(endingTime):
	}
	if ended := s.end(); ended != nil {
		return ended
	}
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	return broke(err)
}

// CloseSend ends the stream in order. Whoever still reads it sees its end and
// no failure, also when the API does not answer in time.
func (s *stream) CloseSend() error {
	defer s.cut()
	s.finish(io.EOF)
	closed := make(chan error, 1)
	go func() { closed <- s.conn.Close(websocket.StatusNormalClosure, "") }()
	select {
	case err := <-closed:
		return err
	case <-time.After(endingTime):
		return nil
	}
}
