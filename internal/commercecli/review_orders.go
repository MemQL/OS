package commercecli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	commerce "github.com/MemQL/OS/commerceapp"
)

// reviewOrdersCredentials is where this container alone mounts the app's
// credential, a different app than the sales report's: this one may read
// buyers' addresses.
const reviewOrdersCredentials = "/etc/review-orders/credentials"

// ReviewOrders runs the container that reads paid orders for review
// invitations. Like the sales reader it has no API session and no database
// configuration. It writes no order down: it answers over a socket in a
// directory that only its own user can open.
func ReviewOrders() int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	err := serveOrders(ctx, nil, reviewOrdersCredentials, os.Getenv("MEMQL_REVIEW_ORDERS_DIR"), os.Getenv(commerce.PaidOrdersPin), os.Getenv("MEMQL_REVIEW_ORDERS_LIVE") == "on")
	if err != nil {
		fmt.Fprintln(os.Stderr, "Review orders reader stopped. Check its store, directory and credential.")
		return 1
	}
	return 0
}

func serveOrders(ctx context.Context, rt http.RoundTripper, path, dir, pin string, live bool) error {
	store, ok := commerce.PaidStore(pin)
	if !ok {
		return invalid
	}
	store.Development = !live
	if err := privateDir(dir); err != nil {
		return err
	}
	socket := filepath.Join(dir, commerce.PaidOrdersSocket)
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) { // of a reader that was stopped
		return invalid
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return invalid
	}
	token := &readToken{rt: rt, path: path, host: store.Domain}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: &commerce.PaidReader{Binding: store.Binding, Transport: rt, Token: token.get}}
	defer context.AfterFunc(ctx, func() { server.Close() })()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// readToken keeps one exchanged token for a minute, so a pass that asks for
// each buyer's order does not exchange one for each. No token lives under two
// minutes (exchangeGrant).
type readToken struct {
	rt         http.RoundTripper
	path, host string

	mu    sync.Mutex
	value string
	until time.Time
}

func (t *readToken) get(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if time.Now().Before(t.until) {
		return t.value, nil
	}
	raw, err := os.ReadFile(t.path)
	defer clear(raw)
	if err != nil {
		return "", invalid
	}
	value, scope, err := exchangeGrant(ctx, t.rt, t.host, raw)
	if err != nil {
		return "", err
	}
	// Exactly what the read takes: an app that may do more is not the one
	// that was approved for it.
	granted := strings.Split(scope, ",")
	slices.Sort(granted)
	if !slices.Equal(granted, []string{"read_orders", "read_products"}) {
		return "", invalid
	}
	t.value, t.until = value, time.Now().Add(time.Minute)
	return value, nil
}
