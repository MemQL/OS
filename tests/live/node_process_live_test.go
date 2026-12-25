//go:build live

package live

// node_process_live_test.go -- nodes of a test that run in processes of their
// own, and what stands in for everything beyond this Mac.
//
// A node takes its settings from its process, some of them anew at every use.
// So two nodes that hold different ones at the same moment, as while an instance
// restarts node by node, need a process each. This program has every app that a
// node has (hasEveryApp): started with standInsSetting it is a node, and runs no
// test.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/MemQL/Engine/app"

	// The apps of node/main.go.
	_ "github.com/MemQL/OS/assistantdoor"
	_ "github.com/MemQL/OS/branding"
	_ "github.com/MemQL/OS/campaigns"
	_ "github.com/MemQL/OS/commerceapp"
	_ "github.com/MemQL/OS/deployables"
	_ "github.com/MemQL/OS/discovery/reads"
	_ "github.com/MemQL/OS/email"
	_ "github.com/MemQL/OS/fleet"
	_ "github.com/MemQL/OS/interface/store"
	_ "github.com/MemQL/OS/pipelines"
	_ "github.com/MemQL/OS/wholesale"
	_ "github.com/MemQL/OS/work"
)

// standInsSetting makes this program a node. It holds the address of the
// stand-ins that the test has for everything beyond this Mac.
const standInsSetting = "LIVE_NODE_STAND_INS"

func init() {
	asNode = func() bool {
		address := os.Getenv(standInsSetting)
		if address == "" {
			return false
		}
		http.DefaultTransport = wayOut(address)
		if len(os.Args) == 1 {
			go endWithTheTest()
		}
		app.Main()
		return true
	}
}

// endWithTheTest ends a node when the test that started it is gone, also when
// that was killed and could stop nothing: then the node's input ends.
func endWithTheTest() {
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(1)
}

// wayOut is how the requests of a node in its own process leave it. One to this
// Mac goes where it is sent. Every other arrives at the stand-ins, in the clear
// and under the name of the host it was meant for: there is nobody there who
// could hold that host's certificate.
func wayOut(standIns string) http.RoundTripper {
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		if host, _, _ := net.SplitHostPort(address); !net.ParseIP(host).IsLoopback() {
			address = standIns
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	way := http.DefaultTransport.(*http.Transport).Clone()
	way.Proxy, way.DialContext, way.DialTLSContext = nil, dial, dial
	return way
}

// standIns are the mail service, the stores and the host of a repository, as
// the other live tests stand in for them. They answer this process, and at an
// address on this Mac the nodes in processes of their own.
type standIns struct {
	mail    *endToEndACS
	tokens  map[string]string // the token that each store's address takes
	source  *sourceUpstream
	address string
}

func newStandIns(t *testing.T) *standIns {
	t.Helper()
	before := http.DefaultTransport
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	s := &standIns{
		source: &sourceUpstream{repoURL: "https://github.com/example/sample", commits: map[string][]byte{}, original: onThisMac{t, before}},
		tokens: map[string]string{},
	}
	s.mail = &endToEndACS{key: key, next: s.source}
	http.DefaultTransport = storefrontProbeFixture{next: s.mail, tokens: s.tokens}
	server := httptest.NewServer(&httputil.ReverseProxy{
		Transport: http.DefaultTransport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = "https", r.In.Host, r.In.Host
		},
	})
	t.Cleanup(func() {
		server.Close()
		http.DefaultTransport = before
	})
	s.address = server.Listener.Addr().String()
	return s
}

// onThisMac lets requests go to this Mac and to nowhere else. One to an address
// that nobody stands in for fails the test, whichever node it came from.
type onThisMac struct {
	t    *testing.T
	next http.RoundTripper
}

func (o onThisMac) RoundTrip(r *http.Request) (*http.Response, error) {
	if net.ParseIP(r.URL.Hostname()).IsLoopback() {
		return o.next.RoundTrip(r)
	}
	o.t.Errorf("something asked %s for an answer, and nobody stands in for it", r.URL.Host)
	return nil, errors.New("nobody stands in for this address")
}

// testNode is a node that a test starts again with other settings. It keeps its
// addresses, and has a new id each time, as a container of a cluster has.
type testNode struct {
	kind, name         string
	http, stream, mesh string

	id     string
	given  map[string]string // what it was started with last, beside its own
	starts int
}

func newTestNode(t *testing.T, kind, name string) testNode {
	t.Helper()
	return testNode{kind: kind, name: name, http: keptAddress(t), stream: keptAddress(t), mesh: keptAddress(t)}
}

// restartable is a testNode in this process, or in one of its own.
type restartable interface {
	start(t *testing.T, ctx context.Context, given map[string]string)
	stop(t *testing.T)
	is() *testNode
}

func (n *testNode) is() *testNode { return n }

// settings are those of the node's next start: the ones given, and its own.
func (n *testNode) settings(given map[string]string) map[string]string {
	n.starts++
	n.id, n.given = fmt.Sprintf("%s-%d", n.name, n.starts), given
	settings := maps.Clone(given)
	maps.Copy(settings, map[string]string{
		"MEMQL_NODE_TYPE": n.kind, "MEMQL_NODE_ID": n.id, "MEMQL_SERVER_ADDRESS": n.http, "MEMQL_GRPC_ADDRESS": n.stream,
		// Where it listens for the other nodes, and where it tells them that it does.
		"MEMQL_NODE_SERVICE_ADDRESS": n.mesh, "MEMQL_NODE_ADDRESS": n.mesh,
	})
	return settings
}

// log is the file that the node's next start writes its log to.
func (n *testNode) log(t *testing.T) *os.File {
	t.Helper()
	log, err := os.CreateTemp(t.TempDir(), n.id+"-*.log")
	if err != nil {
		t.Fatal(err)
	}
	recordNodeLog(t, log.Name())
	return log
}

// processNode is a node in a process of its own.
type processNode struct {
	testNode
	standIns string
	env      []string // what it was started with last, beside this process's own
	process  *exec.Cmd
	ended    chan struct{}
}

// newProcessNode is a node that is yet to be started.
func newProcessNode(t *testing.T, kind, name string, out *standIns) *processNode {
	t.Helper()
	hasEveryApp(t)
	n := &processNode{testNode: newTestNode(t, kind, name), standIns: out.address}
	t.Cleanup(func() { n.stop(t) })
	return n
}

// hasEveryApp fails unless this program has each app that the nodes' own program
// is built with.
func hasEveryApp(t *testing.T) {
	t.Helper()
	apps := func(path string) (names []string) {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			if spec.Name != nil && spec.Name.Name == "_" {
				names = append(names, spec.Path.Value)
			}
		}
		return names
	}
	here, node := apps("tests/live/node_process_live_test.go"), apps("node/main.go")
	for _, name := range node {
		if !slices.Contains(here, name) {
			t.Fatalf("a node is built with %s, and this program is not", name)
		}
	}
	if len(node) == 0 {
		t.Fatal("node/main.go names no app")
	}
}

// hereNode is a node in the test's own process, where the test has its engine.
// What it is started with are the settings of this process from then on.
type hereNode struct {
	testNode
	node *app.Node
	said *os.File // its log
}

func newHereNode(t *testing.T, kind, name string) *hereNode {
	t.Helper()
	n := &hereNode{testNode: newTestNode(t, kind, name)}
	t.Cleanup(func() { n.stop(t) })
	return n
}

func (n *hereNode) start(t *testing.T, ctx context.Context, given map[string]string) {
	t.Helper()
	for name, value := range n.settings(given) {
		t.Setenv(name, value)
	}
	n.said = n.log(t)
	// Some parts of a node write what they log to the standard output, whatever
	// the node is given to log with: at its start, and while it seeds the instance.
	stdout := os.Stdout
	os.Stdout = n.said
	defer func() { os.Stdout = stdout }()
	// A node whose port somebody else has is never ready. The limit is that of the
	// start: a node that runs goes on.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	node, err := app.Start(ctx, slog.New(slog.NewJSONHandler(n.said, nil)))
	if err != nil {
		t.Fatalf("starting %s: %v", n.id, err)
	}
	n.node = node
	if err := node.SeedsDone(ctx); err != nil {
		t.Fatalf("starting %s: %v", n.id, err)
	}
}

func (n *hereNode) stop(t *testing.T) {
	t.Helper()
	if n.node == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := n.node.Stop(ctx); err != nil {
		t.Errorf("stopping %s: %v", n.id, err)
	}
	n.node = nil
	n.said.Close()
}

// keptPort is the port that keptAddress has tried last, or 0.
var keptPort int

// keptAddress is an address on this Mac that a node still finds free when it
// comes back to it: its port is one of those that this run was given, after the
// twelve of the script's own nodes (scripts/live.sh). No two calls answer the
// same one.
func keptAddress(t *testing.T) string {
	t.Helper()
	if keptPort == 0 {
		base, err := strconv.Atoi(os.Getenv("LIVE_PORT_BASE"))
		if err != nil {
			t.Fatal("run this through `make test-live`, which gives a run its ports")
		}
		keptPort = base + 11
	}
	for range 100 {
		keptPort++
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", keptPort))
		if err == nil {
			address := l.Addr().String()
			l.Close()
			return address
		}
	}
	t.Fatal("no port is free for a node")
	return ""
}

// start starts the node with the settings given, and returns when it takes
// requests.
func (n *processNode) start(t *testing.T, ctx context.Context, given map[string]string) {
	t.Helper()
	n.begin(t, ctx, given)
	n.ready(t, ctx)
}

// begin starts the node's process.
func (n *processNode) begin(t *testing.T, ctx context.Context, given map[string]string) {
	t.Helper()
	// Nothing in front of the node has to learn first that it stops.
	n.env = []string{standInsSetting + "=" + n.standIns, "MEMQL_SHUTDOWN_DRAIN_DELAY=-1ns"}
	for name, value := range n.settings(given) {
		n.env = append(n.env, name+"="+value)
	}
	log, process, ended := n.log(t), n.program(t, ctx), make(chan struct{})
	process.Stdout, process.Stderr = log, log
	if _, err := process.StdinPipe(); err != nil { // open for as long as the test is there
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatalf("starting %s: %v", n.id, err)
	}
	n.process, n.ended = process, ended
	go func() {
		defer close(ended)
		_ = process.Wait()
		log.Close()
	}()
}

// ready waits until the node takes requests.
func (n *processNode) ready(t *testing.T, ctx context.Context) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		if answer, err := http.Get("http://" + n.http + "/readyz"); err == nil {
			answer.Body.Close()
			if answer.StatusCode == http.StatusOK {
				return
			}
		}
		select {
		case <-n.ended:
			t.Fatalf("%s ended before it was ready", n.id)
		case <-ctx.Done():
			t.Fatalf("%s is not ready: %v", n.id, ctx.Err())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is not ready after two minutes", n.id)
		}
	}
}

// stop ends the node as a cluster does, and returns when it is gone.
func (n *processNode) stop(t *testing.T) {
	t.Helper()
	if n.process == nil {
		return
	}
	_ = n.process.Process.Signal(syscall.SIGTERM)
	select {
	case <-n.ended:
	case <-time.After(45 * time.Second):
		_ = n.process.Process.Kill()
		<-n.ended
		t.Errorf("%s did not stop within 45 seconds", n.id)
	}
	n.process = nil
}

// program is the node's own program with the settings of the node, and with
// arguments when it is run beside it, as by somebody in the node's container.
func (n *processNode) program(t *testing.T, ctx context.Context, args ...string) *exec.Cmd {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := exec.CommandContext(ctx, program, args...)
	run.Env = append(os.Environ(), n.env...) // the last of a name is the one that counts
	return run
}

// run runs the node's program beside it. It answers what it printed, and the
// status it ended with.
func (n *processNode) run(t *testing.T, ctx context.Context, args ...string) (printed []byte, status int) {
	t.Helper()
	run := n.program(t, ctx, args...)
	var stdout, stderr bytes.Buffer
	run.Stdout, run.Stderr = &stdout, &stderr
	err := run.Run()
	if ended := (*exec.ExitError)(nil); err != nil && !errors.As(err, &ended) || stderr.Len() > 0 {
		t.Fatalf("%s: %v: %s", strings.Join(args, " "), err, hushed(stderr.String()))
	}
	return stdout.Bytes(), run.ProcessState.ExitCode()
}

// whatWentWrong shows the last warnings and errors that each node of a failed
// test has logged, and each of them once.
func whatWentWrong(t *testing.T) {
	t.Helper()
	for _, path := range nodeLogPaths(t) {
		log, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
			continue
		}
		var lines []string
		before := map[string]bool{}
		for _, line := range bytes.Split(log, []byte("\n")) {
			var said map[string]any
			if json.Unmarshal(line, &said) != nil {
				// What is no line of the log is a fault of the program itself.
				if len(bytes.TrimSpace(line)) > 0 {
					lines = append(lines, string(line))
				}
				continue
			}
			if said["level"] == "ERROR" || said["level"] == "WARN" {
				for _, name := range []string{"level", "service", "version"} {
					delete(said, name)
				}
				at, parts := said["time"], []string{fmt.Sprint(said["msg"])}
				delete(said, "time")
				delete(said, "msg")
				for _, name := range slices.Sorted(maps.Keys(said)) {
					parts = append(parts, fmt.Sprintf("%s=%v", name, said[name]))
				}
				if text := strings.Join(parts, " "); !before[text] {
					before[text] = true
					lines = append(lines, fmt.Sprint(at, " ", text))
				}
			}
		}
		if len(lines) > 0 {
			t.Logf("%s:\n%s", filepath.Base(path), hushed(strings.Join(lines[max(0, len(lines)-25):], "\n")))
		}
	}
}

// hushed is text without the secrets of this run, and without anything that
// could be a sealed value.
func hushed(text string) string {
	connectionSecrets.Lock()
	defer connectionSecrets.Unlock()
	for secret, what := range connectionSecrets.what {
		text = strings.ReplaceAll(text, secret, "["+what+"]")
	}
	return couldBeSealed.ReplaceAllString(text, "[sealed]")
}
