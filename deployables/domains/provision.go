package domains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// Outcome is what one provisioning attempt saw.
type Outcome struct {
	// Applied is true once the Certificate is in place, whether or not the
	// Ingress went in after it or the certificate is Ready yet.
	Applied bool
	// CertificateReady gates live. Applying a Certificate is not holding one:
	// a status that went live on the apply would tell somebody their domain was
	// serving while browsers were still handed the ingress controller's
	// self-signed default.
	CertificateReady bool
	// Reason is a typed failure, or empty on success.
	Reason string
	// Detail is the cluster's own sentence for that failure.
	Detail string
	// Note is what to show while waiting: the certificate's own condition
	// message when there is one.
	Note string
}

// Provisioner applies and removes a custom domain's cluster objects.
type Provisioner interface {
	// Bind applies the Certificate and the exact-host Ingress, idempotently,
	// and reports whether the certificate is Ready.
	Bind(ctx context.Context, req BindRequest) (Outcome, error)
	// Unbind removes both objects. Absent is success.
	Unbind(ctx context.Context, req BindRequest) (Outcome, error)
	// Describe names the substrate, for the boot log.
	Describe() string
}

// BindRequest is everything a provisioner needs.
type BindRequest struct {
	Hostname     string
	DomainID     string
	SiteID       string
	Namespace    string
	Issuer       string
	IngressClass string
	Service      string
	Port         int
}

// shortID is the bare short id of a row id that may arrive in full
// (`v1:deployables:customDomain:<short>`) or bare. The objects carry the short
// one: a Kubernetes label value cannot hold a colon.
func shortID(id string) string {
	id = strings.TrimSpace(id)
	return id[strings.LastIndex(id, ":")+1:]
}

// objectName is the name both objects carry: `custom-domain-<short id>`.
//
// Keyed on the row id, not the hostname. A hostname needs sanitising to be an
// object name, and any sanitiser maps two distinct hostnames onto one name for
// some pair of inputs: one binding silently overwriting another's Ingress. The
// row id is already short, unique and the thing being reconciled.
func objectName(domainID string) string {
	id := strings.ToLower(shortID(domainID))
	id = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			return r
		default:
			return '-'
		}
	}, id)
	id = strings.Trim(id, "-")
	if id == "" {
		id = "unknown"
	}
	if len(id) > 200 {
		id = id[:200]
	}
	return "custom-domain-" + id
}

// fieldManager is the server-side-apply owner of both objects. Server-side
// apply tracks ownership per manager, so one value is what keeps every apply
// of these objects the same actor doing the same job.
const fieldManager = "memql-custom-domain"

// IngressObject is the exact-host Ingress that routes a client's hostname to
// the sites Service.
//
// An exact host, never a wildcard: the instance's own `*.<domain>` rule cannot
// match a client's domain at all, and the ingress controller builds a
// certificate-bearing server per rule host, so the rule and the tls entry both
// name it.
//
// It carries no issuer annotation: the explicit Certificate owns issuance and
// renewal, and an annotation would have ingress-shim create a second
// Certificate for the same Secret, competing with the one the sweep reads.
//
// The site's id is an annotation, not a label. A label value holds at most 63
// characters, and a published package's site id is "pkg-" and 64 hex
// characters: as a label, the API server refuses the whole Ingress.
func IngressObject(req BindRequest) map[string]any {
	name := objectName(req.DomainID)
	return map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "Ingress",
		"metadata": map[string]any{
			"name":      name,
			"namespace": req.Namespace,
			"labels": map[string]any{
				"app.kubernetes.io/part-of": "memql",
				"app.kubernetes.io/name":    "custom-domain",
				"memql/custom-domain-id":    shortID(req.DomainID),
			},
			"annotations": map[string]any{
				"memql/custom-domain-siteId": shortID(req.SiteID),
			},
		},
		"spec": map[string]any{
			"ingressClassName": req.IngressClass,
			"tls": []any{map[string]any{
				"hosts":      []any{req.Hostname},
				"secretName": name + "-tls",
			}},
			"rules": []any{map[string]any{
				"host": req.Hostname,
				"http": map[string]any{
					"paths": []any{map[string]any{
						"path":     "/",
						"pathType": "Prefix",
						"backend": map[string]any{
							"service": map[string]any{
								"name": req.Service,
								"port": map[string]any{"number": req.Port},
							},
						},
					}},
				},
			}},
		},
	}
}

// CertificateObject is the cert-manager Certificate for the one exact host.
//
// One dnsName. A wildcard name fails the whole ACME order rather than just its
// own name, and HTTP-01 cannot issue one in any case -- and HTTP-01 is what
// works here, because the DNS already points at this instance: which is why the
// pointing check passes before this object is created.
func CertificateObject(req BindRequest) map[string]any {
	name := objectName(req.DomainID)
	return map[string]any{
		"apiVersion": "cert-manager.io/v1",
		"kind":       "Certificate",
		"metadata": map[string]any{
			"name":      name,
			"namespace": req.Namespace,
			"labels": map[string]any{
				"app.kubernetes.io/part-of": "memql",
				"app.kubernetes.io/name":    "custom-domain",
				"memql/custom-domain-id":    shortID(req.DomainID),
			},
		},
		"spec": map[string]any{
			"secretName": name + "-tls",
			"dnsNames":   []any{req.Hostname},
			"issuerRef": map[string]any{
				"name":  strings.TrimSpace(req.Issuer),
				"kind":  "ClusterIssuer",
				"group": "cert-manager.io",
			},
		},
	}
}

// apiProvisioner writes the objects through the Kubernetes API server with the
// pod's own ServiceAccount.
type apiProvisioner struct{ kube *kubeClient }

// NewAPIProvisioner builds the in-cluster provisioner, or reports why this
// process cannot reach the Kubernetes API.
func NewAPIProvisioner() (Provisioner, error) {
	kube, err := newKubeClient()
	if err != nil {
		return nil, err
	}
	return &apiProvisioner{kube: kube}, nil
}

func (p *apiProvisioner) Describe() string { return "kubernetes api (in-cluster ServiceAccount)" }

func (p *apiProvisioner) Bind(ctx context.Context, req BindRequest) (Outcome, error) {
	if strings.TrimSpace(req.Issuer) == "" {
		// Refuse, do not approximate. A Certificate with an empty issuerRef is
		// accepted by the API server and then sits Pending forever: a pretend
		// success. The honest answer is to say so, every pass.
		return Outcome{Reason: ReasonNoACMEIssuer, Detail: "this cluster declares no ACME issuer, so no certificate can be requested for " + req.Hostname}, nil
	}

	name := objectName(req.DomainID)
	// The Certificate first. Applied, it can be issued over HTTP-01 even while
	// another Ingress still serves the host -- the challenge is answered by the
	// solver's own route -- so a refused Ingress does not hold the certificate
	// back, and the refusal is reported with the certificate already in place.
	if err := p.apply(ctx, certificatePath(req.Namespace, name), CertificateObject(req)); err != nil {
		return Outcome{Reason: ReasonIssuanceFailed, Detail: apiDetail(err)}, nil
	}
	if err := p.apply(ctx, ingressPath(req.Namespace, name), IngressObject(req)); err != nil {
		return Outcome{Applied: true, Reason: ReasonIssuanceFailed, Detail: apiDetail(err)}, nil
	}

	ready, note := p.certificateReady(ctx, req.Namespace, name)
	return Outcome{Applied: true, CertificateReady: ready, Note: note}, nil
}

func (p *apiProvisioner) Unbind(ctx context.Context, req BindRequest) (Outcome, error) {
	name := objectName(req.DomainID)
	// The Certificate first, so cert-manager stops renewing before the route
	// disappears: no window where a renewal races the deletion.
	if err := p.delete(ctx, certificatePath(req.Namespace, name)); err != nil {
		return Outcome{Reason: ReasonRemovalFailed, Detail: apiDetail(err)}, nil
	}
	if err := p.delete(ctx, ingressPath(req.Namespace, name)); err != nil {
		return Outcome{Reason: ReasonRemovalFailed, Detail: apiDetail(err)}, nil
	}
	return Outcome{Applied: true}, nil
}

// apiDetail is what a refused call reports on the binding: the API server's own
// message when it sent one, which is the sentence a person can act on, and the
// whole error otherwise.
func apiDetail(err error) string {
	var se *StatusError
	if errors.As(err, &se) {
		if m := se.Message(); m != "" {
			return m
		}
	}
	return err.Error()
}

// apply is a server-side apply: idempotent by construction, so re-running the
// sweep over a bound domain is free. A second apply of an unchanged object is
// a no-op at the API server and starts no new ACME order.
func (p *apiProvisioner) apply(ctx context.Context, path string, obj map[string]any) error {
	body, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	// force=true because this is the owner. Without it, a field another
	// manager touched (an operator's one-off kubectl edit) makes every later
	// apply fail with a conflict nothing on the binding can explain.
	q := path + "?fieldManager=" + fieldManager + "&force=true"
	_, err = p.kube.Do(ctx, http.MethodPatch, q, "application/apply-patch+yaml", body)
	return err
}

// delete removes an object, treating absent as success: unbinding twice is a
// legitimate thing for a retry to do. On the status code, never the message.
func (p *apiProvisioner) delete(ctx context.Context, path string) error {
	_, err := p.kube.Do(ctx, http.MethodDelete, path, "", nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// certificateReady reads the Certificate's Ready condition. Its message is
// carried through verbatim as the note: cert-manager's own wording is what
// somebody debugging a stuck order would go and read anyway.
func (p *apiProvisioner) certificateReady(ctx context.Context, namespace, name string) (bool, string) {
	raw, err := p.kube.Do(ctx, http.MethodGet, certificatePath(namespace, name), "", nil)
	if err != nil {
		return false, "could not read the certificate's status: " + err.Error()
	}
	var doc struct {
		Status struct {
			Conditions []struct {
				Type    string `json:"type"`
				Status  string `json:"status"`
				Message string `json:"message"`
			} `json:"conditions"`
		} `json:"status"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false, "could not read the certificate's status: " + err.Error()
	}
	for _, c := range doc.Status.Conditions {
		if c.Type != "Ready" {
			continue
		}
		if strings.EqualFold(c.Status, "True") {
			return true, c.Message
		}
		return false, strings.TrimSpace(c.Message)
	}
	return false, "the certificate has no Ready condition yet -- cert-manager has not started the order"
}

func ingressPath(namespace, name string) string {
	return fmt.Sprintf("apis/networking.k8s.io/v1/namespaces/%s/ingresses/%s", namespace, name)
}

func certificatePath(namespace, name string) string {
	return fmt.Sprintf("apis/cert-manager.io/v1/namespaces/%s/certificates/%s", namespace, name)
}

// NewLazyProvisioner builds the real provisioner with factory on first use,
// once, and hands every call to it.
//
// When factory fails, this node cannot reach the Kubernetes API, and that is
// not a reason to fail at start: bindings still verify, and their guidance
// still reads. Every Bind is then refused as issuance_failed and every Unbind
// as removal_failed, the detail saying why, so each binding records it rather
// than waiting with nothing to explain it.
func NewLazyProvisioner(factory func() (Provisioner, error)) Provisioner {
	return &lazyProvisioner{factory: factory}
}

type lazyProvisioner struct {
	factory func() (Provisioner, error)
	once    sync.Once
	built   Provisioner
	why     string
}

// get builds the provisioner on first use, and returns it, or nil and why
// there is none.
func (p *lazyProvisioner) get() (Provisioner, string) {
	p.once.Do(func() {
		if p.factory == nil {
			p.why = "no provisioner is configured"
			return
		}
		built, err := p.factory()
		switch {
		case err != nil:
			p.why = err.Error()
		case built == nil:
			p.why = "no provisioner was built"
		default:
			p.built = built
		}
	})
	return p.built, p.why
}

func (p *lazyProvisioner) Describe() string {
	built, why := p.get()
	if built == nil {
		return "none (" + why + ")"
	}
	return built.Describe()
}

func (p *lazyProvisioner) Bind(ctx context.Context, req BindRequest) (Outcome, error) {
	built, why := p.get()
	if built == nil {
		return Outcome{Reason: ReasonIssuanceFailed, Detail: "this node cannot provision cluster objects: " + why}, nil
	}
	return built.Bind(ctx, req)
}

func (p *lazyProvisioner) Unbind(ctx context.Context, req BindRequest) (Outcome, error) {
	built, why := p.get()
	if built == nil {
		return Outcome{Reason: ReasonRemovalFailed, Detail: "this node cannot remove cluster objects: " + why}, nil
	}
	return built.Unbind(ctx, req)
}
