package apistream

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MemQL/Engine/component/auth"
	memqlv1 "github.com/MemQL/Engine/component/grpc/gen"
	"github.com/MemQL/Engine/component/identity"
	"github.com/MemQL/Engine/component/server/memqlws"
	"github.com/MemQL/Engine/core/grpclimits"
	"github.com/MemQL/Engine/core/publicerror"
	"github.com/MemQL/Engine/sdk/go/client"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"nhooyr.io/websocket"
)

const token = "fixture-token"

// greeting is the API's first message, from a node that also says something
// this package does not know.
const greeting = `{"messageId":"m0","serverHello":{"nodeId":"node-1","version":"v1","laterField":{"a":1}},"laterPart":true}`

// behind has the names that this computer's proxy leads to servers of the
// tests, as HOST:443. The environment names the proxy, and Go reads that once.
var behind sync.Map

func TestMain(m *testing.M) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		address, known := behind.Load(r.Host)
		if r.Method != http.MethodConnect || !known {
			http.Error(w, "not a name of these tests", http.StatusForbidden)
			return
		}
		there, err := net.Dial("tcp", address.(string))
		if err != nil {
			http.Error(w, "nobody is there", http.StatusBadGateway)
			return
		}
		defer there.Close()
		w.WriteHeader(http.StatusOK)
		here, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer here.Close()
		go io.Copy(there, here)
		io.Copy(here, there)
	}))
	for _, name := range []string{"https_proxy", "NO_PROXY", "no_proxy"} {
		os.Unsetenv(name)
	}
	os.Setenv("HTTPS_PROXY", proxy.URL)
	os.Exit(m.Run())
}

// listen serves h over TLS at an address of this computer, and returns the
// address with the options that trust it.
func listen(t *testing.T, h http.Handler) (string, Options) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return "wss://" + srv.Listener.Addr().String(), Options{Token: token, RootCAs: pool}
}

// small is a server of one web socket: it says greeting and hands the socket
// to serve.
func small(t *testing.T, serve func(*websocket.Conn)) (string, Options) {
	t.Helper()
	return bare(t, func(conn *websocket.Conn, _ net.Conn) { serve(conn) })
}

// bare is small with the connection under the web socket too, for what a web
// socket does not do by itself.
func bare(t *testing.T, serve func(*websocket.Conn, net.Conn)) (string, Options) {
	t.Helper()
	return listen(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		under := &held{ResponseWriter: w}
		conn, err := websocket.Accept(under, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		if err := conn.Write(r.Context(), websocket.MessageText, []byte(greeting)); err != nil {
			t.Error(err)
			return
		}
		serve(conn, under.conn)
	}))
}

// held keeps the connection that a web socket takes over.
type held struct {
	http.ResponseWriter
	conn net.Conn
}

func (h *held) Hijack() (conn net.Conn, buffered *bufio.ReadWriter, err error) {
	conn, buffered, err = http.NewResponseController(h.ResponseWriter).Hijack()
	h.conn = conn
	return conn, buffered, err
}

type answer func(memqlv1.MemqlService_StreamServer, *memqlv1.MemqlClientMessage) error

// node is the message stream behind the Engine's web socket.
type node struct {
	memqlv1.UnimplementedMemqlServiceServer
	answer answer
	hellos atomic.Int32
	bearer atomic.Value
}

func (n *node) Stream(s memqlv1.MemqlService_StreamServer) error {
	md, _ := metadata.FromIncomingContext(s.Context())
	n.bearer.Store(strings.Join(md.Get("authorization"), ","))
	for {
		m, err := s.Recv()
		if err != nil {
			return nil
		}
		if m.GetClientHello() == nil {
			err = n.answer(s, m)
		} else {
			n.hellos.Add(1)
			err = s.Send(&memqlv1.MemqlServerMessage{CorrelateTo: m.GetMessageId(), Payload: &memqlv1.MemqlServerMessage_ServerHello{
				ServerHello: &memqlv1.ServerHello{NodeId: "node-1", Version: "v1"}}})
		}
		if err != nil {
			return err
		}
	}
}

// engine starts the Engine's own web-socket handler in front of a node, behind
// a check of the token such as the API's.
func engine(t *testing.T, reply answer) (*node, string, Options) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n := &node{answer: reply}
	srv := grpc.NewServer(grpc.MaxRecvMsgSize(grpclimits.MaxMessageBytes), grpc.MaxSendMsgSize(grpclimits.MaxMessageBytes))
	memqlv1.RegisterMemqlServiceServer(srv, n)
	go srv.Serve(listener)
	t.Cleanup(srv.Stop)
	quiet := slog.New(slog.DiscardHandler)
	bridge, err := memqlws.New(memqlws.Options{Logger: quiet, Endpoint: listener.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	address, opts := listen(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/memql/ws" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			identity.WriteHTTPError(w, r, quiet, http.StatusUnauthorized, "unauthenticated", "the token is not the test's")
			return
		}
		claims := map[string]any{"role": "admin", "sub": "tester"}
		bridge.ServeHTTP(w, r.WithContext(auth.ContextWithClaims(r.Context(), claims)))
	}))
	return n, address, opts
}

func open(t *testing.T, address string, opts Options) memqlv1.MemqlService_StreamClient {
	t.Helper()
	stream, err := Dial(t.Context(), address, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stream.CloseSend() })
	return stream
}

// dispatch is the SDK's own reader of a stream. It ends with the stream.
func dispatch(t *testing.T, address string, opts Options) *client.Dispatcher {
	t.Helper()
	d := client.NewDispatcher(open(t, address, opts), nil)
	go d.Run()
	return d
}

func rows(m *memqlv1.MemqlClientMessage, result *memqlv1.Result) *memqlv1.MemqlServerMessage {
	return &memqlv1.MemqlServerMessage{CorrelateTo: m.GetMessageId(), Payload: &memqlv1.MemqlServerMessage_QueryResult{
		QueryResult: &memqlv1.QueryResultChunk{RequestId: m.GetExecuteQuery().GetRequestId(), Done: true, Result: result}}}
}

func row(t *testing.T, fields map[string]any) *structpb.Value {
	t.Helper()
	v, err := structpb.NewValue(fields)
	if err != nil {
		t.Error(err)
	}
	return v
}

func TestQueriesAreAnswered(t *testing.T) {
	n, address, opts := engine(t, func(s memqlv1.MemqlService_StreamServer, m *memqlv1.MemqlClientMessage) error {
		text := m.GetExecuteQuery().GetQuery()
		if text == "query nothing()" {
			return s.Send(rows(m, nil))
		}
		return s.Send(rows(m, &memqlv1.Result{Data: []*structpb.Value{row(t, map[string]any{"id": "one", "asked": text})}, Meta: &memqlv1.ResultMeta{TookMs: 3}}))
	})
	queries := client.NewQueryClient(dispatch(t, address, opts))
	var all sync.WaitGroup
	for i := range 4 {
		all.Go(func() {
			text := fmt.Sprintf("query people(page: %d)", i)
			result, err := queries.ExecuteNamed(t.Context(), "people", text)
			if err != nil {
				t.Error(err)
				return
			}
			if got := result.Rows(); len(got) != 1 || got[0]["id"] != "one" || got[0]["asked"] != text {
				t.Errorf("%s: %v", text, got)
			}
		})
	}
	all.Wait()
	result, err := queries.ExecuteNamed(t.Context(), "nothing", "query nothing()")
	if err != nil || len(result.Rows()) != 0 {
		t.Errorf("an answer without rows: %v %v", result, err)
	}
	if got := n.bearer.Load(); got != "Bearer "+token {
		t.Errorf("the API was given %q", got)
	}
	if got := n.hellos.Load(); got != 1 {
		t.Errorf("%d hellos; the web socket's own handler sends the one there is", got)
	}
}

func TestAnAdministratorsRequestIsAnswered(t *testing.T) {
	_, address, opts := engine(t, func(s memqlv1.MemqlService_StreamServer, m *memqlv1.MemqlClientMessage) error {
		asked := m.GetIdentityAdmin()
		if asked.GetIssueEnrolmentLink().GetUserId() != "u1" {
			t.Errorf("the API was asked %v", m)
		}
		return s.Send(&memqlv1.MemqlServerMessage{CorrelateTo: m.GetMessageId(), Payload: &memqlv1.MemqlServerMessage_IdentityAdminResult{
			IdentityAdminResult: &memqlv1.IdentityAdminResult{RequestId: asked.GetRequestId(), Ok: true, EnrolmentUrl: "https://identity.example.test/enroll?code=fixture"}}})
	})
	reply, err := dispatch(t, address, opts).SendAndWait(t.Context(), &memqlv1.MemqlClientMessage{Payload: &memqlv1.MemqlClientMessage_IdentityAdmin{
		IdentityAdmin: &memqlv1.IdentityAdminMsg{RequestId: "r1", Request: &memqlv1.IdentityAdminMsg_IssueEnrolmentLink{
			IssueEnrolmentLink: &memqlv1.IssueEnrolmentLinkRequest{UserId: "u1"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	result := reply.GetIdentityAdminResult()
	if !result.GetOk() || result.GetRequestId() != "r1" || result.GetEnrolmentUrl() != "https://identity.example.test/enroll?code=fixture" {
		t.Errorf("the answer is %v", result)
	}
}

func TestARefusalAtTheOpeningSaysTheStatus(t *testing.T) {
	quiet := slog.New(slog.DiscardHandler)
	says := func(status int, code string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			identity.WriteHTTPError(w, r, quiet, status, code, "a test's refusal")
		})
	}
	_, address, opts := engine(t, nil)
	opts.Token = "another-token"
	for _, tc := range []struct {
		name    string
		address string
		opts    Options
		want    Refusal
		says    string
	}{
		{"the Engine's own", address, opts, Refusal{Status: 401, Code: "unauthenticated"}, "refused"},
		{"an account that is switched off", "", Options{}, Refusal{Status: 401, Code: "account_not_active"}, "refused"},
		{"a session that could not be checked", "", Options{}, Refusal{Status: 503, Code: "session_check_unavailable"}, "try again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.address == "" {
				tc.address, tc.opts = listen(t, says(tc.want.Status, tc.want.Code))
			}
			_, err := Dial(t.Context(), tc.address, tc.opts)
			var got *Refusal
			if !errors.As(err, &got) {
				t.Fatalf("a refusal is %T: %v", err, err)
			}
			if got.Status != tc.want.Status || got.Code != tc.want.Code || !publicerror.IsRef(got.Reference) {
				t.Errorf("the refusal is %+v, want %+v with a reference", *got, tc.want)
			}
			for _, part := range []string{fmt.Sprint(tc.want.Status), tc.want.Code, got.Reference, tc.says} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%q does not say %q", err, part)
				}
			}
			if tc.want.Status >= 500 && strings.Contains(err.Error(), "refused") {
				t.Errorf("%q calls a failure a refusal", err)
			}
		})
	}
}

func TestARefusedOpeningLeavesNoConnection(t *testing.T) {
	closed := make(chan struct{}, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			closed <- struct{}{}
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)
	if _, err := Dial(t.Context(), "ws"+strings.TrimPrefix(srv.URL, "http"), Options{Token: token}); err == nil {
		t.Fatal("a refusal opened a stream")
	}
	isDone(t, closed, "the connection of a refused opening is still open")
}

// isDone waits for the other side to have seen what it waits for.
func isDone(t *testing.T, done <-chan struct{}, otherwise string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error(otherwise)
	}
}

func TestOnlyWhatTheAPIMeansToSayIsRepeated(t *testing.T) {
	for name, body := range map[string]string{
		"a page":         "<html>fixture-token</html>",
		"nothing":        "",
		"not its words":  `{"code":"<b>fixture-token</b>","error_id":"ERR-fixture-token"}`,
		"not a text":     `{"code":7,"error_id":["fixture-token"]}`,
		"half an answer": `{"code":"fixture-token`,
	} {
		t.Run(name, func(t *testing.T) {
			address, opts := listen(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, body)
			}))
			_, err := Dial(t.Context(), address, opts)
			var got *Refusal
			if !errors.As(err, &got) || *got != (Refusal{Status: 404}) {
				t.Fatalf("the answer is %+v: %v", got, err)
			}
			if !strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "fixture") {
				t.Errorf("the error is %q", err)
			}
		})
	}
}

func TestTheTokenGoesToTheAddressAlone(t *testing.T) {
	var elsewhere atomic.Int32
	other, _ := listen(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	address, opts := listen(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https"+strings.TrimPrefix(other, "wss")+"/memql/ws", http.StatusTemporaryRedirect)
	}))
	_, err := Dial(t.Context(), address, opts)
	var got *Refusal
	if !errors.As(err, &got) || got.Status != http.StatusTemporaryRedirect {
		t.Errorf("an address that sends on: %v", err)
	}
	if elsewhere.Load() != 0 {
		t.Error("the token was sent on")
	}
}

func TestAClosedStreamHoldsItsReason(t *testing.T) {
	reference := publicerror.NewRef()
	t.Run("the Engine's own", func(t *testing.T) {
		_, address, opts := engine(t, func(memqlv1.MemqlService_StreamServer, *memqlv1.MemqlClientMessage) error {
			refusal, err := status.New(codes.PermissionDenied, publicerror.Message).
				WithDetails(&errdetails.ErrorInfo{Reason: "session_revoked", Metadata: map[string]string{"error_id": reference}})
			if err != nil {
				t.Error(err)
			}
			return refusal.Err()
		})
		_, err := client.NewQueryClient(dispatch(t, address, opts)).ExecuteNamed(t.Context(), "people", "query people()")
		var closed *Closed
		if !errors.As(err, &closed) || closed.Code != 1008 || closed.Reason != reference {
			t.Fatalf("the query ended with %v", err)
		}
		if !strings.Contains(err.Error(), reference) || !strings.Contains(err.Error(), "1008") {
			t.Errorf("%q does not say why the API closed", err)
		}
	})
	for _, want := range []Closed{{1011, reference}, {4001, "account_switched"}, {1001, ""}, {1008, "two\nlines"}, {1000, reference}} {
		t.Run(fmt.Sprint(want.Code, want.Reason), func(t *testing.T) {
			address, opts := small(t, func(conn *websocket.Conn) { conn.Close(websocket.StatusCode(want.Code), want.Reason) })
			stream := open(t, address, opts)
			ended := func(when string, err error) {
				t.Helper()
				var closed *Closed
				if !errors.As(err, &closed) || *closed != want {
					t.Errorf("%s: the stream ended with %v, want %+v", when, err, want)
				} else if strings.Contains(err.Error(), "\n") {
					t.Errorf("%s: %q takes more than its line", when, err)
				}
			}
			_, err := stream.Recv()
			ended("the first read", err)
			_, err = stream.Recv()
			ended("the next read", err)
			ended("a message", stream.Send(&memqlv1.MemqlClientMessage{}))
			stream.CloseSend()
			_, err = stream.Recv()
			ended("a read after the client's own end", err)
		})
	}
	t.Run("the end of a finished stream", func(t *testing.T) {
		address, opts := small(t, func(conn *websocket.Conn) { conn.Close(websocket.StatusNormalClosure, "") })
		if _, err := open(t, address, opts).Recv(); err != io.EOF {
			t.Errorf("the stream ended with %v, want io.EOF", err)
		}
	})
	t.Run("no word at all", func(t *testing.T) {
		address, opts := small(t, func(conn *websocket.Conn) { conn.CloseNow() })
		if _, err := open(t, address, opts).Recv(); err == nil || err.Error() != "the connection to the API broke: EOF" {
			t.Errorf("a connection that broke ended the stream with %v", err)
		}
	})
	t.Run("no word at all, and nobody reads", func(t *testing.T) {
		address, opts := small(t, func(conn *websocket.Conn) { conn.CloseNow() })
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		stream, err := Dial(ctx, address, opts)
		for err == nil {
			err = stream.Send(&memqlv1.MemqlClientMessage{})
		}
		if !strings.HasPrefix(err.Error(), "the connection to the API broke: ") {
			t.Errorf("a connection that broke ended a request with %v", err)
		}
	})
}

// A request can go out just as the API closes. Whoever sent it hears why, though
// only the stream's reader is told.
func TestARequestHearsWhyTheAPIClosed(t *testing.T) {
	want := Closed{1008, publicerror.NewRef()}
	address, opts := small(t, func(conn *websocket.Conn) {
		conn.Read(context.Background())
		conn.Close(websocket.StatusCode(want.Code), want.Reason)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second) // a whole second for each would be too long
	defer cancel()
	for i := range 100 {
		stream, err := Dial(ctx, address, opts)
		if err != nil {
			t.Fatal(err)
		}
		for range 100 { // the more hangs on a stream's context, the longer its end takes
			context.AfterFunc(stream.Context(), func() {})
		}
		go stream.Recv()
		for err == nil {
			err = stream.Send(&memqlv1.MemqlClientMessage{})
		}
		var closed *Closed
		if !errors.As(err, &closed) || *closed != want {
			t.Fatalf("request %d: the stream ended with %v, want %+v", i, err, want)
		}
	}
}

func TestAnAPIThatIsNotThereIsNamedAsThat(t *testing.T) {
	const want = "the API cannot be reached: dial tcp 127.0.0.1:1: connect: connection refused"
	if _, err := Dial(t.Context(), "ws://127.0.0.1:1", Options{Token: token}); err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

// Each of these takes six bytes in the API's JSON, so the text that carries them
// is longer than a message may be. The message is not.
func TestABigAnswerArrivesWhole(t *testing.T) {
	big := strings.Repeat("<", 6<<20)
	_, address, opts := engine(t, func(s memqlv1.MemqlService_StreamServer, m *memqlv1.MemqlClientMessage) error {
		return s.Send(rows(m, &memqlv1.Result{Data: []*structpb.Value{row(t, map[string]any{"text": big})}}))
	})
	result, err := client.NewQueryClient(dispatch(t, address, opts)).ExecuteNamed(t.Context(), "page", "query page()")
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Rows(); len(got) != 1 || got[0]["text"] != big {
		t.Error("a big answer is not the one that was sent")
	}
}

func TestAnAnswerOverTheLimitEndsTheStream(t *testing.T) {
	message := func(size int) []byte { // of size bytes, measured as the API does
		m := &memqlv1.MemqlServerMessage{MessageId: strings.Repeat("a", size-5)}
		if got := proto.Size(m); got != size {
			t.Errorf("the message has %d bytes, want %d", got, size)
		}
		text, err := protojson.Marshal(m)
		if err != nil {
			t.Error(err)
		}
		return text
	}
	at, over := message(grpclimits.MaxMessageBytes), message(grpclimits.MaxMessageBytes+1)
	address, opts := small(t, func(conn *websocket.Conn) {
		conn.Write(context.Background(), websocket.MessageText, at)
		conn.Write(context.Background(), websocket.MessageText, over)
	})
	stream := open(t, address, opts)
	if got, err := stream.Recv(); err != nil || got.GetMessageId() == "" {
		t.Fatalf("an answer at the limit: %d bytes, %v", len(got.GetMessageId()), err)
	}
	if _, err := stream.Recv(); err == nil || err.Error() != "the API's answer is over 32 MiB" {
		t.Errorf("an answer over the limit: %v", err)
	}
}

// The text of an answer has a limit of its own, and one that goes on is not
// read beyond it.
func TestATextOverTheLimitEndsTheStream(t *testing.T) {
	if maxText != 6*grpclimits.MaxMessageBytes {
		t.Errorf("a text may have %d bytes", maxText)
	}
	usual := maxText
	maxText = 1 << 20
	t.Cleanup(func() { maxText = usual })
	const message = `{"messageId":"m"}`
	blanks := func(size int) []byte { return bytes.Repeat([]byte(" "), size) }
	address, opts := small(t, func(conn *websocket.Conn) {
		conn.Write(context.Background(), websocket.MessageText, append([]byte(message), blanks(1<<20-len(message))...))
		text, err := conn.Writer(context.Background(), websocket.MessageText)
		if err != nil {
			t.Error(err)
			return
		}
		text.Write(append([]byte(message), blanks(1<<20+64<<10)...)) // the last of an unfinished text stays in a buffer
		conn.Read(context.Background())
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, err := Dial(ctx, address, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := stream.Recv(); err != nil || got.GetMessageId() != "m" {
		t.Fatalf("a text at the limit: %v, %v", got, err)
	}
	if _, err := stream.Recv(); err == nil || err.Error() != "the API's answer is over 1 MiB of text" {
		t.Errorf("a text over the limit: %v", err)
	}
}

const notWhole = "the API's answer did not arrive whole, or it cannot be read"

func TestAnAnswerThatCannotBeReadEndsTheStream(t *testing.T) {
	gone := make(chan struct{})
	address, opts := small(t, func(conn *websocket.Conn) {
		conn.Write(context.Background(), websocket.MessageText, []byte("fixture-token, not a message"))
		conn.Read(context.Background())
		close(gone)
	})
	if _, err := open(t, address, opts).Recv(); err == nil || err.Error() != notWhole {
		t.Errorf("an answer that is no message: %v", err)
	}
	isDone(t, gone, "the connection is still open")
}

// A connection can be cut anywhere in an answer. What came of it is never taken
// for the whole, and the error does not blame the API for what it said.
func TestAnAnswerThatIsCutIsNone(t *testing.T) {
	part := func(first byte, size int, arrives string) []byte { // the start of a frame of size bytes
		return append([]byte{first, 126, byte(size >> 8), byte(size)}, arrives...)
	}
	const text, unfinishedText = 0x81, 0x01 // the only part of a message, and the first of several
	const start = `{"messageId":"`
	cuts := map[string][]byte{"between two parts": part(unfinishedText, len(start), start)}
	for _, n := range []int{0, 1, 511, 512, 513, 1023} {
		cuts[fmt.Sprintf("after %d of 1024 bytes", n)] = part(text, 1024, (start + strings.Repeat("a", 1024))[:n])
	}
	for name, sent := range cuts {
		address, opts := bare(t, func(_ *websocket.Conn, under net.Conn) {
			under.Write(sent)
			under.Close()
		})
		got, err := open(t, address, opts).Recv()
		if err == nil || err.Error() != notWhole && !strings.HasPrefix(err.Error(), "the connection to the API broke: ") {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
	}
}

func TestTheAPIProvesWhoItIs(t *testing.T) {
	var asked atomic.Int32
	address, opts := listen(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	for name, pool := range map[string]*x509.CertPool{"this computer's own list": nil, "another list": x509.NewCertPool()} {
		opts.RootCAs = pool
		_, err := Dial(t.Context(), address, opts)
		if err == nil || !strings.Contains(err.Error(), "certificate") || strings.Contains(err.Error(), token) {
			t.Errorf("%s: a certificate nobody vouches for: %v", name, err)
		}
	}
	if asked.Load() != 0 {
		t.Error("a request went to a server that had not proved who it is")
	}
}

func TestTheOpeningEndsInTime(t *testing.T) {
	silent := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conn.Read(context.Background())
	})
	deaf := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	usual := openingTime
	openingTime = 100 * time.Millisecond
	t.Cleanup(func() { openingTime = usual })
	for name, h := range map[string]http.Handler{"no hello": silent, "no answer": deaf} {
		t.Run(name, func(t *testing.T) {
			address, opts := listen(t, h)
			_, err := Dial(t.Context(), address, opts)
			if err == nil || !strings.Contains(err.Error(), "did not answer within 100ms") {
				t.Errorf("an API that says nothing: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := Dial(ctx, address, opts); !errors.Is(err, context.Canceled) {
				t.Errorf("a stream nobody waits for any more: %v", err)
			}
		})
	}
}

func TestTheAPIGreetsFirst(t *testing.T) {
	gone := make(chan struct{})
	address, opts := listen(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conn.Write(r.Context(), websocket.MessageText, []byte(`{"queryResult":{"done":true}}`))
		conn.Read(context.Background())
		close(gone)
	}))
	if _, err := Dial(t.Context(), address, opts); err == nil {
		t.Error("a server that does not greet as the API does was taken for it")
	}
	isDone(t, gone, "the connection to it is still open")
	for _, want := range []Closed{{1011, publicerror.NewRef()}, {1000, ""}} {
		address, opts := listen(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close(websocket.StatusCode(want.Code), want.Reason)
		}))
		var closed *Closed
		if _, err := Dial(t.Context(), address, opts); !errors.As(err, &closed) || *closed != want {
			t.Errorf("an API that closes in place of its hello: %v, want %+v", err, want)
		}
	}
}

func TestTheStreamEndsWithItsContext(t *testing.T) {
	for name, reads := range map[string]bool{"somebody reads": true, "nobody reads": false} {
		t.Run(name, func(t *testing.T) {
			gone := make(chan struct{})
			address, opts := small(t, func(conn *websocket.Conn) {
				conn.Read(context.Background())
				close(gone)
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stream, err := Dial(ctx, address, opts)
			if err != nil {
				t.Fatal(err)
			}
			read := make(chan error, 1)
			if reads {
				go func() {
					_, err := stream.Recv()
					read <- err
				}()
			}
			cancel()
			select {
			case <-gone:
			case <-time.After(10 * time.Second):
				t.Fatal("the connection outlived its context")
			}
			if err := stream.Send(&memqlv1.MemqlClientMessage{}); !errors.Is(err, context.Canceled) {
				t.Errorf("a message after the end: %v", err)
			}
			if !reads {
				_, err := stream.Recv()
				read <- err
			}
			if err := <-read; !errors.Is(err, context.Canceled) {
				t.Errorf("the stream ended with %v", err)
			}
		})
	}
}

func TestTheClientEndsAStreamInOrder(t *testing.T) {
	ended := make(chan error, 1)
	address, opts := small(t, func(conn *websocket.Conn) {
		_, _, err := conn.Read(context.Background())
		ended <- err
	})
	stream := open(t, address, opts)
	read := make(chan error, 1)
	go func() {
		_, err := stream.Recv()
		read <- err
	}()
	if err := stream.CloseSend(); err != nil {
		t.Errorf("closing: %v", err)
	}
	if err := <-ended; websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Errorf("the API saw the stream end with %v", err)
	}
	if err := <-read; err != io.EOF {
		t.Errorf("the reader saw %v", err)
	}
}

// The end of a stream is the client's to choose. An API that does not answer it
// is not waited for long, and makes no failure of it.
func TestAnEndThatIsNotAnsweredIsShort(t *testing.T) {
	over := make(chan struct{})
	address, opts := small(t, func(conn *websocket.Conn) {
		conn.Write(context.Background(), websocket.MessageText, []byte(`{"messageId":"m"}`))
		<-over
	})
	t.Cleanup(func() { close(over) })
	stream := open(t, address, opts)
	read := make(chan error)
	go func() {
		for range 2 {
			_, err := stream.Recv()
			read <- err
		}
	}()
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the reader waits for more
	started := time.Now()
	if err := stream.CloseSend(); err != nil {
		t.Errorf("closing: %v", err)
	}
	if err := <-read; err != io.EOF {
		t.Errorf("the reader saw %v", err)
	}
	if took := time.Since(started); took > 3*time.Second {
		t.Errorf("it took %s", took)
	}
}

// Once the client has ended the stream nothing goes out any more: no answer to
// it would come.
func TestAStreamThatEndedSendsNothing(t *testing.T) {
	ending, over := make(chan struct{}), make(chan struct{})
	address, opts := bare(t, func(_ *websocket.Conn, under net.Conn) {
		under.Read(make([]byte, 1)) // the client's end is the first it sends
		close(ending)
		<-over
	})
	t.Cleanup(func() { close(over) })
	stream := open(t, address, opts)
	go stream.CloseSend()
	<-ending
	if err := stream.Send(&memqlv1.MemqlClientMessage{}); err != io.EOF {
		t.Errorf("a request after the end: %v", err)
	}
	if _, err := stream.Recv(); err != io.EOF {
		t.Errorf("a read after the end: %v", err)
	}
}

func TestAStreamTakesTheProxy(t *testing.T) {
	address, opts := small(t, func(conn *websocket.Conn) { conn.Read(context.Background()) })
	behind.Store("example.com:443", strings.TrimPrefix(address, "wss://"))
	open(t, "wss://example.com", opts)
}

func TestTheAddressIsTheAPIs(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	// Nothing is contacted: the context has ended, and only an address that is
	// taken comes as far as that.
	for _, address := range []string{"wss://api.example.test", "wss://api.example.test/", "wss://api.example.test:8443",
		"wss://127.0.0.1:7421", "ws://127.0.0.1:7421", "ws://localhost:7421", "ws://[::1]:7421"} {
		if _, err := Dial(ended, address, Options{Token: token}); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", address, err)
		}
	}
	for _, address := range []string{"", "wss://", "wss://:443", "api.example.test", "api.example.test:443", "https://api.example.test",
		"http://127.0.0.1:7421", "grpcs://api.example.test", "ws://api.example.test", "ws://192.0.2.7:7421", "ws://localhost.example.test",
		"wss://person@api.example.test", "wss://api.example.test/memql/ws", "wss://api.example.test/other", "wss://api.example.test?a=b",
		"wss://api.example.test?", "wss://api.example.test#a", " wss://api.example.test", "wss://api.example.test\n", "wss:api.example.test"} {
		_, err := Dial(ended, address, Options{Token: token})
		if err == nil || errors.Is(err, context.Canceled) {
			t.Errorf("%q was taken: %v", address, err)
		}
	}
	if _, err := Dial(ended, "ws://127.0.0.1:7421", Options{Token: token, RootCAs: x509.NewCertPool()}); err == nil || errors.Is(err, context.Canceled) {
		t.Errorf("a list of certificates for an address that shows none: %v", err)
	}
}

func TestAStreamOnThisComputerNeedsNoCertificate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/memql/ws" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Origin") != "" {
			t.Errorf("asked for %s with %q from %q", r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Origin"))
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conn.Write(r.Context(), websocket.MessageText, []byte(greeting))
		conn.Read(context.Background())
	}))
	t.Cleanup(srv.Close)
	open(t, "ws"+strings.TrimPrefix(srv.URL, "http"), Options{Token: token})
}

func TestWhatHappensIsLoggedWithoutTheToken(t *testing.T) {
	var lines bytes.Buffer
	address, opts := small(t, func(conn *websocket.Conn) {
		conn.Close(websocket.StatusInternalError, "ERR-0123456789abcdef0123456789abcdef")
	})
	opts.Logger = slog.New(slog.NewTextHandler(&lines, nil))
	stream := open(t, address, opts)
	stream.Recv()
	for _, want := range []string{address, "node-1", "ERR-0123456789abcdef0123456789abcdef"} {
		if !strings.Contains(lines.String(), want) {
			t.Errorf("the log does not name %s:\n%s", want, &lines)
		}
	}
	if strings.Contains(lines.String(), token) {
		t.Error("the log holds the token")
	}
}
