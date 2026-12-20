// Package pipelineworker is the dedicated dispatcher process. Its cluster
// identity is mounted only on the controller, never on an API or a step.
package pipelineworker

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MemQL/OS/pipelines"
)

type control struct {
	host, namespace, token, image, pool string
	client                              *http.Client
}

var (
	invalid     = errors.New("pipeline operator request refused")
	unavailable = errors.New("pipeline cluster request failed")
	label       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	runID       = regexp.MustCompile(`^run-[0-9a-f]{32}$`)
	jobID       = regexp.MustCompile(`^run-[0-9a-f]{32}-[0-9]{2}$`)
	inputID     = regexp.MustCompile(`^run-[0-9a-f]{32}-[0-9]{2}-source-[0-9]{2}$`)
	revision    = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func readArchive(dir, rev string) ([]byte, error) {
	if !revision.MatchString(rev) {
		return nil, invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, unavailable
	}
	defer root.Close()
	path := rev + ".tar.gz"
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > pipelines.PipelineArchiveLimit {
		return nil, invalid
	}
	f, err := root.Open(path)
	if err != nil {
		return nil, unavailable
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, pipelines.PipelineArchiveLimit+1))
	if err != nil || len(b) == 0 || len(b) > pipelines.PipelineArchiveLimit {
		return nil, invalid
	}
	return b, nil
}

func inCluster(namespace, image, pool string) (*control, error) {
	const root = "/var/run/secrets/kubernetes.io/serviceaccount/"
	ca, err := os.ReadFile(root + "ca.crt")
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(ca) || !label.MatchString(namespace) || namespace == "default" || strings.HasPrefix(namespace, "kube-") || !label.MatchString(pool) {
		return nil, invalid
	}
	return &control{host: "https://kubernetes.default.svc", namespace: namespace, token: root + "token", image: image, pool: pool,
		client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}, CheckRedirect: func(*http.Request, []*http.Request) error { return invalid }}}, nil
}

func (c *control) request(ctx context.Context, verb, path string, payload []byte, metadata bool) ([]byte, error) {
	token, err := os.ReadFile(c.token)
	if err != nil || len(token) == 0 {
		return nil, unavailable
	}
	req, err := http.NewRequestWithContext(ctx, verb, c.host+path, bytes.NewReader(payload))
	if err != nil {
		return nil, invalid
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set("Content-Type", "application/json")
	if metadata {
		req.Header.Set("Accept", "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return nil, unavailable
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, os.ErrNotExist
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, unavailable
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil || !json.Valid(b) {
		return nil, unavailable
	}
	return b, nil
}

// call accepts only the fixed operations emitted by the isolated Runner.
// A named Job is removed with the server-issued UID precondition. Secret
// listings use metadata only and are restricted to a single run label.
func (c *control) call(ctx context.Context, body []byte, a ...string) ([]byte, error) {
	jobs := "/apis/batch/v1/namespaces/" + c.namespace + "/jobs"
	core := "/api/v1/namespaces/" + c.namespace
	switch {
	case slices.Equal(a, []string{"get", "networkpolicies", "-o", "json"}):
		return c.request(ctx, "GET", "/apis/networking.k8s.io/v1/namespaces/"+c.namespace+"/networkpolicies", nil, false)
	case slices.Equal(a, []string{"create", "-f", "-", "-o", "jsonpath={.metadata.uid}"}):
		return c.create(ctx, body, jobs, core)
	case len(a) == 5 && a[0] == "get" && a[1] == "job" && jobID.MatchString(a[2]) && a[3] == "-o" && a[4] == "json":
		return c.request(ctx, "GET", jobs+"/"+a[2], nil, false)
	case len(a) == 6 && a[0] == "get" && a[1] == "jobs" && jobID.MatchString(a[2]) && slices.Equal(a[3:], []string{"--ignore-not-found", "-o", "name"}):
		b, err := c.request(ctx, "GET", jobs+"/"+a[2], nil, false)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return b, err
	case len(a) == 4 && a[0] == "delete" && strings.HasPrefix(a[1], "--raw="+jobs+"/") && a[2] == "-f" && a[3] == "-":
		id := strings.TrimPrefix(a[1], "--raw="+jobs+"/")
		var d struct {
			Preconditions     struct{ UID string }
			PropagationPolicy string
		}
		if !jobID.MatchString(id) || json.Unmarshal(body, &d) != nil || d.Preconditions.UID == "" || d.PropagationPolicy != "Foreground" {
			return nil, invalid
		}
		return c.request(ctx, "DELETE", jobs+"/"+id, body, false)
	case len(a) == 6 && a[0] == "get" && a[1] == "jobs,secrets" && a[2] == "-l" && a[4] == "-o" && a[5] == "name":
		const prefix = "memql.io/pipeline-run="
		if !strings.HasPrefix(a[3], prefix) || !runID.MatchString(strings.TrimPrefix(a[3], prefix)) {
			return nil, invalid
		}
		for _, path := range []string{jobs, core + "/secrets", core + "/pods"} {
			b, err := c.request(ctx, "GET", path+"?limit=1&labelSelector="+url.QueryEscape(a[3]), nil, true)
			var list struct {
				Kind     string
				Metadata struct{ Continue string }
				Items    json.RawMessage
			}
			var items []json.RawMessage
			if err != nil || json.Unmarshal(b, &list) != nil || list.Kind != "PartialObjectMetadataList" || json.Unmarshal(list.Items, &items) != nil {
				return nil, unavailable
			}
			if len(items) > 0 || list.Metadata.Continue != "" {
				return []byte("pending"), nil
			}
		}
		return nil, nil
	}
	return nil, invalid
}

func (c *control) create(ctx context.Context, body []byte, jobs, core string) ([]byte, error) {
	var obj struct {
		Kind, APIVersion string
		Metadata         struct {
			Name, Namespace string
			Labels          map[string]string
		}
	}
	if json.Unmarshal(body, &obj) != nil || obj.Metadata.Namespace != c.namespace {
		return nil, invalid
	}
	name := obj.Metadata.Name
	id := obj.Metadata.Labels["memql.io/pipeline-run"]
	if !runID.MatchString(id) || !strings.HasPrefix(name, id+"-") {
		return nil, invalid
	}
	path := jobs
	switch {
	case obj.Kind == "Secret" && obj.APIVersion == "v1" && inputID.MatchString(name):
		path = core + "/secrets"
	case obj.Kind == "Job" && obj.APIVersion == "batch/v1" && jobID.MatchString(name):
		var m map[string]any
		if json.Unmarshal(body, &m) != nil {
			return nil, invalid
		}
		spec, _ := m["spec"].(map[string]any)
		tmpl, _ := spec["template"].(map[string]any)
		pod, _ := tmpl["spec"].(map[string]any)
		containers, _ := pod["containers"].([]any)
		if len(containers) != 1 || pod["automountServiceAccountToken"] != false || !label.MatchString(c.pool) {
			return nil, invalid
		}
		step, _ := containers[0].(map[string]any)
		if step["image"] != c.image || step["imagePullPolicy"] != "Never" {
			return nil, invalid
		}
		// Autoscaled build nodes may start empty. Only the operator's immutable
		// digest is eligible for pulling. The workload has no network access.
		step["imagePullPolicy"] = "IfNotPresent"
		const key = "memql.io/pipeline-pool"
		pod["nodeSelector"] = map[string]string{key: c.pool}
		pod["tolerations"] = []map[string]string{{"key": key, "operator": "Equal", "value": c.pool, "effect": "NoSchedule"}}
		tmpl["metadata"] = map[string]any{"labels": map[string]string{"memql.io/pipeline-run": id}}
		var err error
		body, err = json.Marshal(m)
		if err != nil {
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	raw, err := c.request(ctx, "POST", path, body, false)
	var response struct{ Metadata struct{ UID string } }
	if err != nil || json.Unmarshal(raw, &response) != nil || response.Metadata.UID == "" {
		return nil, unavailable
	}
	return []byte(response.Metadata.UID), nil
}
