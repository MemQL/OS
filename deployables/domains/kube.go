package domains

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// The projected ServiceAccount files every pod carries, at the path Kubernetes
// mounts them.
const (
	serviceAccountTokenPath     = "/var/run/secrets/kubernetes.io/serviceaccount/token" // #nosec G101 -- a path, not a credential
	serviceAccountCAPath        = "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"
	serviceAccountNamespacePath = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
)

// kubeRequestTimeout bounds a single API-server call, so one wedged connection
// cannot hold a pass open indefinitely.
const kubeRequestTimeout = 30 * time.Second

// noClusterAPI leads every error that says this process cannot reach the
// Kubernetes API, so a reader can tell that from a refusal by the API server.
const noClusterAPI = "no_cluster_api"

// kubeClient is a minimal Kubernetes API-server client authenticated with the
// pod's own projected ServiceAccount: one request method, a token that is
// re-read, and the cluster CA. Plain HTTP against the API server is exactly
// what kubectl does underneath, with no new dependency.
type kubeClient struct {
	base  string // https://host:port
	token string
	// tokenPath is the projected token tokenNow re-reads, with token as its
	// fallback. Empty means token is the whole credential.
	tokenPath string
	// client carries every Do. Its Timeout bounds the whole call, body included.
	client *http.Client
}

// newKubeClient builds the in-cluster client from the pod's environment and
// projected ServiceAccount.
func newKubeClient() (*kubeClient, error) {
	return newKubeClientFromEnv(serviceAccountTokenPath, serviceAccountCAPath)
}

// newKubeClientFromEnv is newKubeClient with the projected files as parameters.
func newKubeClientFromEnv(tokenPath, caPath string) (*kubeClient, error) {
	host := strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_HOST"))
	port := strings.TrimSpace(os.Getenv("KUBERNETES_SERVICE_PORT"))
	if port == "" {
		port = "443"
	}
	if host == "" {
		return nil, fmt.Errorf("%s: KUBERNETES_SERVICE_HOST is unset", noClusterAPI)
	}
	return newInClusterKube(host, port, tokenPath, caPath)
}

// newInClusterKube is the production assembly with the API server's address
// and the projected files as parameters. The real paths exist only inside a
// pod, so this is the seam that lets a test run it.
//
// The token is read once here as the fallback; tokenNow re-reads the file on
// every request, because the kubelet rotates it in place.
func newInClusterKube(host, port, tokenPath, caPath string) (*kubeClient, error) {
	tok, err := os.ReadFile(tokenPath)
	if err != nil {
		return nil, fmt.Errorf("%s: no ServiceAccount token at %s: %w", noClusterAPI, tokenPath, err)
	}
	pem, err := os.ReadFile(caPath)
	if err != nil {
		return nil, fmt.Errorf("%s: no cluster CA at %s: %w", noClusterAPI, caPath, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		// Refuse rather than fall back to the system pool: the API server
		// presents a certificate from the cluster's own CA, and skipping
		// verification on the channel that carries a bearer token is not a
		// fallback.
		return nil, fmt.Errorf("%s: cluster CA at %s parsed to zero certificates", noClusterAPI, caPath)
	}
	c := newKubeClientWith("https://"+net.JoinHostPort(host, port), strings.TrimSpace(string(tok)), &http.Client{
		Timeout: kubeRequestTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		},
	})
	c.tokenPath = tokenPath
	return c, nil
}

// newKubeClientWith builds a client against an explicit API server with an
// explicit token, which is the whole credential: no projected file is read. A
// nil client is the stock transport with the per-call timeout.
func newKubeClientWith(base, token string, client *http.Client) *kubeClient {
	if client == nil {
		client = &http.Client{Timeout: kubeRequestTimeout}
	}
	return &kubeClient{base: base, token: token, client: client}
}

// tokenNow re-reads the projected token, falling back to the one read at
// construction. Projected tokens are bound and rotated, so a process that kept
// the first read would start failing after the token's lifetime: a client that
// worked on the day it was deployed.
func (c *kubeClient) tokenNow() string {
	if c.tokenPath != "" {
		if b, err := os.ReadFile(c.tokenPath); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				return t
			}
		}
	}
	return c.token
}

// Do issues one API-server request and returns the body. path is everything
// after the API server's host, query string included, e.g.
// `apis/networking.k8s.io/v1/namespaces/tenant/ingresses/x`. A non-2xx answer
// is a *StatusError.
func (c *kubeClient) Do(ctx context.Context, method, path, contentType string, body []byte) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/"+strings.TrimPrefix(path, "/"), rdr)
	if err != nil {
		return nil, err
	}
	// No token means an operator's `kubectl proxy` is in front, which adds
	// their credential only to a request naming none.
	if token := c.tokenNow(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, readErr := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, &StatusError{
			Method: method,
			Path:   path,
			Code:   resp.StatusCode,
			Status: resp.Status,
			Body:   strings.TrimSpace(string(out)),
		}
	}
	return out, readErr
}

// StatusError is a non-2xx answer from the API server. It exists so a caller
// branches on the code rather than on the rendered text.
type StatusError struct {
	Method string
	Path   string
	Code   int
	Status string
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: %s: %s", e.Method, e.Path, e.Status, e.Body)
}

// Message is the message of the Status object the API server answers a
// refusal with -- the sentence a person can act on -- or "" when the body is
// not one.
func (e *StatusError) Message() string {
	var status struct {
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(e.Body), &status) != nil {
		return ""
	}
	return strings.TrimSpace(status.Message)
}

// IsNotFound reports whether err is a 404 from the API server.
func IsNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Code == http.StatusNotFound
}
