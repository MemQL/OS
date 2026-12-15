package domains

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDoReturnsStatusErrorOnNon2xx: a refusal is a *StatusError carrying the
// code and the API server's own sentence.
func TestDoReturnsStatusErrorOnNon2xx(t *testing.T) {
	const message = `{"kind":"Status","status":"Failure","message":"container \"step\" in pod ` +
		`\"step-0\" is waiting to start: ContainerCreating","reason":"BadRequest","code":400}`
	const path = "/api/v1/namespaces/memql-pipelines/pods/step-0/log?container=step&follow=true"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, message+"\n")
	}))
	defer srv.Close()
	api := newKubeClientWith(srv.URL, "tok", srv.Client())

	_, err := api.Do(context.Background(), http.MethodGet, path, "", nil)
	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("Do error = %T (%v), want *StatusError", err, err)
	}
	if se.Code != http.StatusBadRequest || se.Method != http.MethodGet || se.Path != path ||
		se.Status != "400 Bad Request" || se.Body != message {
		t.Errorf("StatusError = %+v; want code 400, GET, the path as passed, %q and the API server's body", se, "400 Bad Request")
	}
}

// TestABlankTokenSendsNoAuthorization: a client named with no credential is
// talking to an operator's `kubectl proxy`, which supplies their own, and a
// blank bearer would reach the API server as the credential.
func TestABlankTokenSendsNoAuthorization(t *testing.T) {
	var authorization []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = append(authorization, r.Header.Values("Authorization")...)
		_, _ = io.WriteString(w, "{}")
	}))
	defer srv.Close()
	api := newKubeClientWith(srv.URL, "", srv.Client())
	if _, err := api.Do(context.Background(), http.MethodGet, "apis/batch/v1/namespaces/memql-pipelines/jobs", "", nil); err != nil {
		t.Fatal(err)
	}
	if len(authorization) != 0 {
		t.Fatalf("sent Authorization %q with no token", authorization)
	}
}

// TestNewKubeClientWithSendsTheBearer: the seam sends the token it was given,
// and builds its requests exactly as the in-cluster constructor does.
func TestNewKubeClientWithSendsTheBearer(t *testing.T) {
	type request struct{ method, path, query, authorization, accept string }
	var (
		mu   sync.Mutex
		seen []request
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, request{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"), r.Header.Get("Accept")})
		mu.Unlock()
		_, _ = io.WriteString(w, "{}")
	}))
	defer srv.Close()
	last := func() request {
		mu.Lock()
		defer mu.Unlock()
		return seen[len(seen)-1]
	}

	cases := []struct {
		name   string
		client *http.Client
		call   func(api *kubeClient) error
		want   request
	}{
		{
			name:   "Do",
			client: srv.Client(),
			call: func(api *kubeClient) error {
				_, err := api.Do(context.Background(), http.MethodGet, "apis/batch/v1/namespaces/memql-pipelines/jobs/j", "", nil)
				return err
			},
			want: request{http.MethodGet, "/apis/batch/v1/namespaces/memql-pipelines/jobs/j", "", "Bearer tok-123", "application/json"},
		},
		{
			name:   "Do with a leading slash",
			client: srv.Client(),
			call: func(api *kubeClient) error {
				_, err := api.Do(context.Background(), http.MethodGet, "/apis/batch/v1/namespaces/memql-pipelines/jobs/j", "", nil)
				return err
			},
			want: request{http.MethodGet, "/apis/batch/v1/namespaces/memql-pipelines/jobs/j", "", "Bearer tok-123", "application/json"},
		},
		{
			name:   "a nil client is the stock transport",
			client: nil,
			call: func(api *kubeClient) error {
				_, err := api.Do(context.Background(), http.MethodGet, "api/v1/namespaces", "", nil)
				return err
			},
			want: request{http.MethodGet, "/api/v1/namespaces", "", "Bearer tok-123", "application/json"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(newKubeClientWith(srv.URL, "tok-123", tc.client)); err != nil {
				t.Fatalf("call: %v", err)
			}
			if got := last(); got != tc.want {
				t.Errorf("the server saw %+v, want %+v", got, tc.want)
			}
		})
	}
}

// pemOf is a DER certificate as the PEM a ca.crt file holds.
func pemOf(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// unrelatedCA is a self-signed CA that signed nothing: a trust root no
// certificate in these tests chains to. A second httptest TLS server would not
// do, because every httptest server presents the same built-in certificate.
func unrelatedCA(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "an unrelated test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return der
}

// TestNewInClusterKubeAssemblesTheClientFromTheProjectedFiles characterises
// what the production constructor builds, through the seam that takes the
// projected paths as parameters (the real ones exist only inside a pod). The
// cluster CA read from the file is the only trust root, the token is the file's
// and is re-read on every request, and every call is bounded.
func TestNewInClusterKubeAssemblesTheClientFromTheProjectedFiles(t *testing.T) {
	var (
		mu     sync.Mutex
		bearer string
	)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		bearer = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	dir := t.TempDir()
	tokenFile, caFile := filepath.Join(dir, "token"), filepath.Join(dir, "ca.crt")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	host, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split %s: %v", srv.Listener.Addr(), err)
	}
	seenBearer := func() string {
		mu.Lock()
		defer mu.Unlock()
		return bearer
	}

	write(caFile, pemOf(srv.Certificate().Raw))
	write(tokenFile, "token-1\n")
	api, err := newInClusterKube(host, port, tokenFile, caFile)
	if err != nil {
		t.Fatalf("newInClusterKube: %v", err)
	}

	// What it assembled.
	if want := "https://" + srv.Listener.Addr().String(); api.base != want {
		t.Errorf("base = %q, want %q", api.base, want)
	}
	if api.client.Timeout != kubeRequestTimeout {
		t.Errorf("per-call Timeout = %v, want %v", api.client.Timeout, kubeRequestTimeout)
	}
	tr, ok := api.client.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil || tr.TLSClientConfig.RootCAs == nil || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("transport = %#v, want an *http.Transport pinned to a CA pool with TLS 1.2 or later", api.client.Transport)
	}

	// The CA from the file verifies the server.
	if _, err := api.Do(context.Background(), http.MethodGet, "api/v1/namespaces", "", nil); err != nil {
		t.Fatalf("Do against the server the CA file names: %v", err)
	}

	// The token is the file's, and a rotation in place is picked up by the NEXT request.
	if got := seenBearer(); got != "Bearer token-1" {
		t.Errorf("bearer = %q, want %q", got, "Bearer token-1")
	}
	write(tokenFile, "token-2")
	if _, err := api.Do(context.Background(), http.MethodGet, "api/v1/namespaces", "", nil); err != nil {
		t.Fatalf("Do after rotation: %v", err)
	}
	if got := seenBearer(); got != "Bearer token-2" {
		t.Errorf("bearer after the file was rotated = %q, want %q", got, "Bearer token-2")
	}

	// The control: the CA file is the ONLY trust root. A file naming a different
	// authority must refuse this very server, so the successes above cannot be a
	// system-pool accident.
	write(caFile, pemOf(unrelatedCA(t)))
	wrongCA, err := newInClusterKube(host, port, tokenFile, caFile)
	if err != nil {
		t.Fatalf("newInClusterKube with another CA: %v", err)
	}
	if _, err := wrongCA.Do(context.Background(), http.MethodGet, "api/v1/namespaces", "", nil); err == nil {
		t.Error("a client whose CA file names another authority verified this server")
	}

	// A missing token, a missing CA and a CA with no certificate in it are each
	// refused by name, never papered over with the system pool.
	write(caFile, "not a certificate")
	for name, args := range map[string][4]string{
		"missing token":  {host, port, filepath.Join(dir, "absent"), caFile},
		"missing CA":     {host, port, tokenFile, filepath.Join(dir, "absent")},
		"CA without any": {host, port, tokenFile, caFile},
	} {
		if _, err := newInClusterKube(args[0], args[1], args[2], args[3]); err == nil || !strings.HasPrefix(err.Error(), noClusterAPI+":") {
			t.Errorf("%s: error = %v, want one leading with %q", name, err, noClusterAPI)
		}
	}
}

// TestTokenNowRereadsTheProjectedFileAndFallsBack: the in-cluster token is a
// projected file the kubelet rotates in place, so it is re-read on every
// request, with the token read at construction as the fallback. A client built
// with an explicit token has no such file: that token is the whole credential.
func TestTokenNowRereadsTheProjectedFileAndFallsBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "token")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatalf("write token file: %v", err)
		}
	}
	api := &kubeClient{token: "at-construction", tokenPath: file} // what the in-cluster constructor builds, with another path

	if got := api.tokenNow(); got != "at-construction" {
		t.Errorf("no file yet: tokenNow = %q, want the construction-time token", got)
	}
	write("projected-1\n")
	if got := api.tokenNow(); got != "projected-1" {
		t.Errorf("file present: tokenNow = %q, want %q (the file wins, trimmed)", got, "projected-1")
	}
	write("projected-2")
	if got := api.tokenNow(); got != "projected-2" {
		t.Errorf("file rotated in place: tokenNow = %q, want %q", got, "projected-2")
	}
	write("  \n")
	if got := api.tokenNow(); got != "at-construction" {
		t.Errorf("file blank: tokenNow = %q, want the construction-time token", got)
	}

	explicit := newKubeClientWith("https://k8s.invalid", "explicit", nil)
	if explicit.tokenPath != "" {
		t.Errorf("newKubeClientWith reads the token file %q; an explicit token must be the whole credential", explicit.tokenPath)
	}
	if got := explicit.tokenNow(); got != "explicit" {
		t.Errorf("explicit client: tokenNow = %q, want %q", got, "explicit")
	}
}

// IsNotFound reads the CODE. A string match for "404" would also swallow a 500
// whose body merely mentions one, and on a delete that walks a binding to
// removed with its objects still in the cluster.
func TestIsNotFoundReadsTheCode(t *testing.T) {
	answer := func(code int, body string) error {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}))
		defer srv.Close()
		_, err := newKubeClientWith(srv.URL, "tok", srv.Client()).Do(context.Background(), http.MethodDelete, "apis/networking.k8s.io/v1/namespaces/tenant/ingresses/x", "", nil)
		return err
	}
	notFound := answer(http.StatusNotFound, `{"kind":"Status","reason":"NotFound","code":404}`)
	serverError := answer(http.StatusInternalServerError, `{"kind":"Status","message":"upstream answered 404","code":500}`)
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"a 404":                         {notFound, true},
		"a 404, wrapped":                {fmt.Errorf("deleting: %w", notFound), true},
		"a 500 whose body mentions 404": {serverError, false},
		"an error that only says 404":   {errors.New("404 Not Found"), false},
		"a transport error":             {fmt.Errorf("dial tcp: %w", errors.New("connection refused")), false},
		"no error":                      {nil, false},
	} {
		if got := IsNotFound(tc.err); got != tc.want {
			t.Errorf("%s: IsNotFound = %v, want %v (err: %v)", name, got, tc.want, tc.err)
		}
	}
}

// The API server's address comes from the environment every pod carries, with
// 443 when no port is named; without an address there is no API to reach, and
// the error says so by name.
func TestKubeClientFromTheEnvironment(t *testing.T) {
	dir := t.TempDir()
	tokenFile, caFile := filepath.Join(dir, "token"), filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(tokenFile, []byte("tok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caFile, []byte(pemOf(unrelatedCA(t))), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	if _, err := newKubeClientFromEnv(tokenFile, caFile); err == nil ||
		!strings.HasPrefix(err.Error(), noClusterAPI+":") || !strings.Contains(err.Error(), "KUBERNETES_SERVICE_HOST") {
		t.Errorf("no address: error = %v, want one leading with %q naming KUBERNETES_SERVICE_HOST", err, noClusterAPI)
	}

	for _, tc := range []struct{ host, port, want string }{
		{"10.0.0.1", "", "https://10.0.0.1:443"},
		{" 10.0.0.1 ", " 6443 ", "https://10.0.0.1:6443"},
		{"fd00::1", "443", "https://[fd00::1]:443"},
	} {
		t.Setenv("KUBERNETES_SERVICE_HOST", tc.host)
		t.Setenv("KUBERNETES_SERVICE_PORT", tc.port)
		api, err := newKubeClientFromEnv(tokenFile, caFile)
		if err != nil {
			t.Errorf("host %q port %q: %v", tc.host, tc.port, err)
			continue
		}
		if api.base != tc.want {
			t.Errorf("host %q port %q: base = %q, want %q", tc.host, tc.port, api.base, tc.want)
		}
	}
}

// The API server's refusal is a Status object, and its message is the sentence
// a person can act on. A body that is not one has no message to give.
func TestStatusErrorMessageIsTheAPIServersSentence(t *testing.T) {
	for body, want := range map[string]string{
		`{"kind":"Status","status":"Failure","message":"ingresses.networking.k8s.io \"x\" is forbidden","code":403}`: `ingresses.networking.k8s.io "x" is forbidden`,
		`{"kind":"Status","status":"Failure","code":500}`:                                                            "",
		`<html>502 Bad Gateway</html>`:                                                                               "",
		``:                                                                                                           "",
	} {
		if got := (&StatusError{Body: body}).Message(); got != want {
			t.Errorf("Message of %q = %q, want %q", body, got, want)
		}
	}
}
