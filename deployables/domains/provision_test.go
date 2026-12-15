package domains

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// The Ingress names an EXACT host and never a wildcard: the instance's own
// `*.<domain>` rule is a different zone, and ACME cannot issue a wildcard over
// HTTP-01 in any case.
func TestTheIngressAndCertificateNameExactlyOneHost(t *testing.T) {
	req := BindRequest{
		Hostname: "www.example.com", DomainID: "d1", SiteID: "site1",
		Namespace: "tenant", Issuer: "example-issuer",
		IngressClass: "nginx", Service: "sites", Port: 8080,
	}
	ing, _ := json.Marshal(IngressObject(req))
	cert, _ := json.Marshal(CertificateObject(req))

	for name, doc := range map[string]string{"Ingress": string(ing), "Certificate": string(cert)} {
		if strings.Contains(doc, "*") {
			t.Errorf("the %s carries a wildcard: %s", name, doc)
		}
		if !strings.Contains(doc, "www.example.com") {
			t.Errorf("the %s does not name the hostname", name)
		}
	}
	// Both must resolve to the SAME Secret, or the Ingress terminates TLS with
	// a certificate cert-manager is writing somewhere else.
	if !strings.Contains(string(ing), "custom-domain-d1-tls") || !strings.Contains(string(cert), "custom-domain-d1-tls") {
		t.Error("the Ingress and the Certificate do not agree on the TLS Secret name")
	}
}

// KEYED ON THE ROW ID, NOT THE HOSTNAME. Two hostnames that sanitise to one
// object name would be one binding silently overwriting another's Ingress.
func TestObjectNameIsDerivedFromTheRowIdAndIsAlwaysLegal(t *testing.T) {
	for in, want := range map[string]string{
		"abc123":      "custom-domain-abc123",
		"ABC-123":     "custom-domain-abc-123",
		"weird_id!!":  "custom-domain-weird-id",
		"--leading--": "custom-domain-leading",
	} {
		if got := objectName(in); got != want {
			t.Errorf("objectName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := objectName(""); got != "custom-domain-unknown" {
		t.Errorf("objectName(\"\") = %q, want a usable fallback", got)
	}
}

// The API provisioner refuses rather than applying a Certificate with an empty
// issuerRef, which the API server ACCEPTS and then leaves Pending forever.
func TestTheAPISubstrateRefusesWithNoIssuerRatherThanApplyingAPendingCertificate(t *testing.T) {
	p := &apiProvisioner{kube: nil} // never reached: the refusal is before any call
	out, err := p.Bind(context.Background(), BindRequest{Hostname: "www.example.com", DomainID: "d1", Namespace: "tenant"})
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if out.Reason != ReasonNoACMEIssuer {
		t.Fatalf("reason = %q, want %q", out.Reason, ReasonNoACMEIssuer)
	}
	if out.Applied {
		t.Error("the refusal claimed the objects were applied")
	}
}

// ingress-shim names its Certificate after tls.secretName. Our explicit
// Certificate has a different name, so enabling the shim produces two renewal
// controllers for the same Secret.
func TestExplicitCertificateDoesNotEnableIngressShim(t *testing.T) {
	req := BindRequest{Hostname: "example.com", DomainID: "d1", Namespace: "tenant", Issuer: "example-issuer", IngressClass: "nginx", Service: "sites", Port: 8080}
	cases := map[string][]map[string]any{
		"domain": {IngressObject(req), CertificateObject(req)},
	}
	for name, objects := range cases {
		t.Run(name, func(t *testing.T) {
			certificates := map[string]int{}
			for _, obj := range objects {
				if obj["kind"] == "Certificate" {
					spec := obj["spec"].(map[string]any)
					certificates[spec["secretName"].(string)]++
					if spec["issuerRef"].(map[string]any)["name"] != "example-issuer" {
						t.Fatal("explicit certificate lost its issuer")
					}
				}
			}
			for _, obj := range objects {
				if obj["kind"] != "Ingress" {
					continue
				}
				annotations, _ := obj["metadata"].(map[string]any)["annotations"].(map[string]any)
				for _, key := range []string{"cert-manager.io/cluster-issuer", "cert-manager.io/issuer", "kubernetes.io/tls-acme"} {
					if _, ok := annotations[key]; ok {
						t.Errorf("Ingress enables competing certificate controller through %s", key)
					}
				}
				for _, tls := range obj["spec"].(map[string]any)["tls"].([]any) {
					secret := tls.(map[string]any)["secretName"].(string)
					if certificates[secret] != 1 {
						t.Errorf("TLS Secret %s has %d explicit certificate owners", secret, certificates[secret])
					}
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// The API provisioner against a fake API server
// ---------------------------------------------------------------------------

// fakeAPI answers the API provisioner's calls and records them in order.
type fakeAPI struct {
	mu    sync.Mutex
	calls []apiCall
}

type apiCall struct {
	method, path, query, contentType string
	body                             []byte
}

// newFakeAPI serves answer (nil answers every call 200 with an empty object)
// and returns the provisioner pointed at it.
func newFakeAPI(t *testing.T, answer func(method, path string) (int, string)) (*fakeAPI, *apiProvisioner) {
	t.Helper()
	f := &fakeAPI{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, apiCall{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Type"), body})
		f.mu.Unlock()
		code, out := http.StatusOK, "{}"
		if answer != nil {
			code, out = answer(r.Method, r.URL.Path)
		}
		w.WriteHeader(code)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	return f, &apiProvisioner{kube: newKubeClientWith(srv.URL, "tok", srv.Client())}
}

// seen is every call as "METHOD path", in order.
func (f *fakeAPI) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, c := range f.calls {
		out = append(out, c.method+" "+c.path)
	}
	return out
}

// statusBody is the Status object the API server answers a refusal with.
func statusBody(code int, reason, message string) string {
	b, _ := json.Marshal(map[string]any{
		"kind": "Status", "apiVersion": "v1", "metadata": map[string]any{},
		"status": "Failure", "message": message, "reason": reason, "code": code,
	})
	return string(b)
}

func testBindRequest() BindRequest {
	return BindRequest{
		Hostname: "www.example.com", DomainID: "d1", SiteID: "site1",
		Namespace: "tenant", Issuer: "example-issuer",
		IngressClass: "nginx", Service: "sites", Port: 8080,
	}
}

const (
	testCertificatePath = "/apis/cert-manager.io/v1/namespaces/tenant/certificates/custom-domain-d1"
	testIngressPath     = "/apis/networking.k8s.io/v1/namespaces/tenant/ingresses/custom-domain-d1"
)

// THE CERTIFICATE BEFORE THE INGRESS. Applied first, the Certificate can be
// issued over HTTP-01 while another Ingress still serves the host, because the
// challenge is answered by the solver's own route. And an Ingress the cluster
// refuses -- here an ingress controller refusing a host and path another
// Ingress already defines -- is an issuance failure in the API server's own
// words, with the certificate already applied.
func TestBindAppliesTheCertificateBeforeTheIngress(t *testing.T) {
	const refusal = `admission webhook "validate.nginx.ingress.kubernetes.io" denied the request: ` +
		`host "www.example.com" and path "/" is already defined in ingress other/other-site`
	api, p := newFakeAPI(t, func(method, path string) (int, string) {
		if method == http.MethodPatch && path == testIngressPath {
			return http.StatusBadRequest, statusBody(http.StatusBadRequest, "BadRequest", refusal)
		}
		return http.StatusOK, "{}"
	})

	out, err := p.Bind(context.Background(), testBindRequest())
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	want := []string{"PATCH " + testCertificatePath, "PATCH " + testIngressPath}
	if got := api.seen(); !reflect.DeepEqual(got, want) {
		t.Errorf("the API server saw %v, want the Certificate applied and then the Ingress: %v", got, want)
	}
	if out.Reason != ReasonIssuanceFailed {
		t.Errorf("reason = %q, want %q", out.Reason, ReasonIssuanceFailed)
	}
	if out.Detail != refusal {
		t.Errorf("detail = %q, want the API server's message %q", out.Detail, refusal)
	}
	if !out.Applied {
		t.Error("the Certificate is applied and the outcome says nothing was")
	}
	if out.CertificateReady {
		t.Error("a refused Ingress reported a Ready certificate")
	}
}

// The Certificate refused: nothing routes to a host with no certificate on the
// way, so the Ingress is not applied, and the outcome says what the API server
// said.
func TestBindWithTheCertificateRefusedAppliesNoIngress(t *testing.T) {
	const refusal = `certificates.cert-manager.io "custom-domain-d1" is forbidden: User "system:serviceaccount:tenant:workbench" cannot patch resource "certificates"`
	api, p := newFakeAPI(t, func(method, path string) (int, string) {
		if path == testCertificatePath {
			return http.StatusForbidden, statusBody(http.StatusForbidden, "Forbidden", refusal)
		}
		return http.StatusOK, "{}"
	})
	out, err := p.Bind(context.Background(), testBindRequest())
	if err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if got, want := api.seen(), []string{"PATCH " + testCertificatePath}; !reflect.DeepEqual(got, want) {
		t.Errorf("the API server saw %v, want only the refused Certificate apply %v", got, want)
	}
	if out.Applied || out.Reason != ReasonIssuanceFailed || out.Detail != refusal {
		t.Errorf("outcome = %+v, want nothing applied, %q and the API server's message", out, ReasonIssuanceFailed)
	}
}

// Both objects are server-side applied under the one field manager, forced
// because this is their owner, and the Certificate's Ready condition decides
// readiness, its message carried through as the note.
func TestBindAppliesServerSideAndReadsTheReadyCondition(t *testing.T) {
	for name, tc := range map[string]struct {
		certificate string
		ready       bool
		note        string
	}{
		"ready": {
			certificate: `{"status":{"conditions":[{"type":"Issuing","status":"False"},{"type":"Ready","status":"True","message":"Certificate is up to date and has not expired"}]}}`,
			ready:       true, note: "Certificate is up to date and has not expired",
		},
		"not ready yet": {
			certificate: `{"status":{"conditions":[{"type":"Ready","status":"False","message":" Issuing certificate as Secret does not exist "}]}}`,
			note:        "Issuing certificate as Secret does not exist",
		},
		"no Ready condition": {
			certificate: `{"status":{}}`,
			note:        "the certificate has no Ready condition yet -- cert-manager has not started the order",
		},
	} {
		t.Run(name, func(t *testing.T) {
			api, p := newFakeAPI(t, func(method, path string) (int, string) {
				if method == http.MethodGet && path == testCertificatePath {
					return http.StatusOK, tc.certificate
				}
				return http.StatusOK, "{}"
			})
			out, err := p.Bind(context.Background(), testBindRequest())
			if err != nil {
				t.Fatalf("Bind: %v", err)
			}
			want := Outcome{Applied: true, CertificateReady: tc.ready, Note: tc.note}
			if out != want {
				t.Errorf("outcome = %+v, want %+v", out, want)
			}
			if got, want := api.seen(), []string{"PATCH " + testCertificatePath, "PATCH " + testIngressPath, "GET " + testCertificatePath}; !reflect.DeepEqual(got, want) {
				t.Fatalf("the API server saw %v, want %v", got, want)
			}
			for i, obj := range []map[string]any{CertificateObject(testBindRequest()), IngressObject(testBindRequest())} {
				call := api.calls[i]
				if call.query != "fieldManager=memql-custom-domain&force=true" || call.contentType != "application/apply-patch+yaml" {
					t.Errorf("%s %s?%s as %q, want a forced server-side apply by memql-custom-domain", call.method, call.path, call.query, call.contentType)
				}
				var sent map[string]any
				wantBody, _ := json.Marshal(obj)
				var wantSent map[string]any
				_ = json.Unmarshal(wantBody, &wantSent)
				if err := json.Unmarshal(call.body, &sent); err != nil || !reflect.DeepEqual(sent, wantSent) {
					t.Errorf("%s sent %s, want %s", call.path, call.body, wantBody)
				}
			}
		})
	}
}

// Unbind deletes the Certificate first, so cert-manager stops renewing before
// the route disappears, and an object already gone is success: unbinding twice
// is a legitimate thing for a retry to do.
func TestUnbindDeletesTheCertificateThenTheIngressAndTreatsNotFoundAsGone(t *testing.T) {
	api, p := newFakeAPI(t, func(method, path string) (int, string) {
		if path == testCertificatePath {
			return http.StatusNotFound, statusBody(http.StatusNotFound, "NotFound", `certificates.cert-manager.io "custom-domain-d1" not found`)
		}
		return http.StatusOK, "{}"
	})
	out, err := p.Unbind(context.Background(), testBindRequest())
	if err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if out != (Outcome{Applied: true}) {
		t.Errorf("outcome = %+v, want the removal applied", out)
	}
	if got, want := api.seen(), []string{"DELETE " + testCertificatePath, "DELETE " + testIngressPath}; !reflect.DeepEqual(got, want) {
		t.Errorf("the API server saw %v, want %v", got, want)
	}
}

// A deletion the cluster refuses is a removal failure in the API server's own
// words -- nothing is being issued on this path. A 500 whose body mentions a
// 404 is a refusal, not an object already gone.
func TestUnbindReportsARefusedDeletionAsARemovalFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		code    int
		message string
	}{
		"forbidden":                     {http.StatusForbidden, `ingresses.networking.k8s.io "custom-domain-d1" is forbidden`},
		"a 500 whose body mentions 404": {http.StatusInternalServerError, "etcd answered 404 for a lease"},
	} {
		t.Run(name, func(t *testing.T) {
			_, p := newFakeAPI(t, func(method, path string) (int, string) {
				if path == testIngressPath {
					return tc.code, statusBody(tc.code, "Refused", tc.message)
				}
				return http.StatusOK, "{}"
			})
			out, err := p.Unbind(context.Background(), testBindRequest())
			if err != nil {
				t.Fatalf("Unbind: %v", err)
			}
			if out.Applied || out.Reason != ReasonRemovalFailed || out.Detail != tc.message {
				t.Errorf("outcome = %+v, want nothing applied, %q and %q", out, ReasonRemovalFailed, tc.message)
			}
		})
	}
}

// labelValue is the API server's rule for a label value: at most 63
// characters, alphanumeric at both ends, '-', '_' and '.' between. A colon is
// not allowed, so a full row id in a label is an apply refused with 422.
var labelValue = regexp.MustCompile(`^(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])?$`)

// A row id may arrive in full. The objects carry the bare short id, in their
// names and their labels, and a bare id gives the very same objects. The site's
// id rides in an annotation, not a label: a published package's site id is
// "pkg-" and 64 hex characters, past a label value's 63.
func TestTheObjectsCarryTheBareShortIDOfAFullRowID(t *testing.T) {
	for _, tc := range []struct{ domain, site string }{
		{"abc123", "s1"},
		{"0f8fad5b-d9cb-469f-a165-70867728950e", "7c9e6679-7425-40de-944b-e07fc1f90ae7"},
		{"0f8fad5b-d9cb-469f-a165-70867728950e", "pkg-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
	} {
		full := testBindRequest()
		full.DomainID = "v1:deployables:customDomain:" + tc.domain
		full.SiteID = "v1:deployables:site:" + tc.site
		bare := testBindRequest()
		bare.DomainID, bare.SiteID = tc.domain, tc.site

		for _, build := range []func(BindRequest) map[string]any{IngressObject, CertificateObject} {
			obj := build(full)
			meta := obj["metadata"].(map[string]any)
			labels := meta["labels"].(map[string]any)
			if meta["name"] != "custom-domain-"+tc.domain {
				t.Errorf("%s is named %v, want custom-domain-%s", obj["kind"], meta["name"], tc.domain)
			}
			if labels["memql/custom-domain-id"] != tc.domain {
				t.Errorf("%s is labelled with the domain %v, want %s", obj["kind"], labels["memql/custom-domain-id"], tc.domain)
			}
			annotations, _ := meta["annotations"].(map[string]any)
			if obj["kind"] == "Ingress" && annotations["memql/custom-domain-siteId"] != tc.site {
				t.Errorf("the Ingress is annotated with the site %v, want %s", annotations["memql/custom-domain-siteId"], tc.site)
			}
			if _, ok := labels["memql/custom-domain-siteId"]; ok {
				t.Errorf("%s carries the site's id as a label, which a long site id breaks", obj["kind"])
			}
			for key, value := range labels {
				if v, _ := value.(string); len(v) > 63 || !labelValue.MatchString(v) {
					t.Errorf("%s label %s=%q is not a valid label value", obj["kind"], key, v)
				}
			}
			if fromBare := build(bare); !reflect.DeepEqual(obj, fromBare) {
				t.Errorf("%s from the full ids differs from the one from the bare ids:\n  %v\n  %v", obj["kind"], obj, fromBare)
			}
		}
		if secret := CertificateObject(full)["spec"].(map[string]any)["secretName"]; secret != "custom-domain-"+tc.domain+"-tls" {
			t.Errorf("the certificate's Secret is %v, want custom-domain-%s-tls", secret, tc.domain)
		}
	}
}

// ---------------------------------------------------------------------------
// The lazy provisioner
// ---------------------------------------------------------------------------

// recordingProvisioner counts dispatches so a test can assert that NONE
// happened.
type recordingProvisioner struct {
	binds   []BindRequest
	unbinds []BindRequest
	out     Outcome
	err     error
}

func (p *recordingProvisioner) Describe() string { return "recording (test)" }

func (p *recordingProvisioner) Bind(_ context.Context, req BindRequest) (Outcome, error) {
	p.binds = append(p.binds, req)
	return p.out, p.err
}

func (p *recordingProvisioner) Unbind(_ context.Context, req BindRequest) (Outcome, error) {
	p.unbinds = append(p.unbinds, req)
	return p.out, p.err
}

// Nothing is built at start: the real provisioner is built on first use, once,
// and every call after it goes to it.
func TestLazyProvisionerBuildsOnFirstUseOnly(t *testing.T) {
	inner := &recordingProvisioner{out: Outcome{Applied: true, CertificateReady: true}}
	built := 0
	p := NewLazyProvisioner(func() (Provisioner, error) {
		built++
		return inner, nil
	})
	if built != 0 {
		t.Fatalf("the provisioner was built %d time(s) before its first use", built)
	}
	out, err := p.Bind(context.Background(), testBindRequest())
	if err != nil || out != inner.out {
		t.Errorf("Bind = %+v, %v; want the real provisioner's %+v", out, err, inner.out)
	}
	if _, err := p.Unbind(context.Background(), testBindRequest()); err != nil {
		t.Errorf("Unbind: %v", err)
	}
	if got := p.Describe(); got != inner.Describe() {
		t.Errorf("Describe = %q, want the real provisioner's %q", got, inner.Describe())
	}
	if built != 1 || len(inner.binds) != 1 || len(inner.unbinds) != 1 {
		t.Errorf("built %d time(s), %d bind(s), %d unbind(s); want 1, 1 and 1", built, len(inner.binds), len(inner.unbinds))
	}
}

// A node that cannot reach the Kubernetes API does not fail: every Bind and
// every Unbind is refused with the reason, which lands on the binding.
func TestLazyProvisionerRefusesEveryCallWhenItCannotBeBuilt(t *testing.T) {
	built := 0
	p := NewLazyProvisioner(func() (Provisioner, error) {
		built++
		return nil, errors.New("no_cluster_api: KUBERNETES_SERVICE_HOST is unset")
	})
	for range 2 {
		out, err := p.Bind(context.Background(), testBindRequest())
		if err != nil || out.Applied || out.Reason != ReasonIssuanceFailed || !strings.Contains(out.Detail, "KUBERNETES_SERVICE_HOST is unset") {
			t.Errorf("Bind = %+v, %v; want %q naming why the API cannot be reached", out, err, ReasonIssuanceFailed)
		}
		out, err = p.Unbind(context.Background(), testBindRequest())
		if err != nil || out.Applied || out.Reason != ReasonRemovalFailed || !strings.Contains(out.Detail, "KUBERNETES_SERVICE_HOST is unset") {
			t.Errorf("Unbind = %+v, %v; want %q naming why the API cannot be reached", out, err, ReasonRemovalFailed)
		}
	}
	if !strings.Contains(p.Describe(), "KUBERNETES_SERVICE_HOST is unset") {
		t.Errorf("Describe = %q, want it to say why there is no provisioner", p.Describe())
	}
	if built != 1 {
		t.Errorf("the factory ran %d times, want once", built)
	}
}

// The production pairing, on a machine that is not in a cluster: the
// provisioner is built without error and refuses every bind with the reason.
func TestTheAPIProvisionerOutsideAClusterRefusesWithTheReason(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	if _, err := NewAPIProvisioner(); err == nil || !strings.Contains(err.Error(), "KUBERNETES_SERVICE_HOST") {
		t.Fatalf("NewAPIProvisioner = %v, want an error naming KUBERNETES_SERVICE_HOST", err)
	}
	out, err := NewLazyProvisioner(NewAPIProvisioner).Bind(context.Background(), testBindRequest())
	if err != nil || out.Reason != ReasonIssuanceFailed || !strings.Contains(out.Detail, "KUBERNETES_SERVICE_HOST") {
		t.Errorf("Bind = %+v, %v; want %q naming KUBERNETES_SERVICE_HOST", out, err, ReasonIssuanceFailed)
	}
}
