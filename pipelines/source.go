package pipelines

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/MemQL/OS/deployables/packages"
)

var repositoryPart = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
var commitSHA = regexp.MustCompile(`^[a-f0-9]{40}$`)

type githubRepo struct{ owner, name string }

func githubRepository(raw string) (githubRepo, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || (!strings.EqualFold(u.Host, "github.com") && !strings.EqualFold(u.Host, "www.github.com")) || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return githubRepo{}, errors.New("source_host_unsupported: expected an HTTPS GitHub repository URL")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) != 2 {
		return githubRepo{}, errors.New("source_unreadable: expected an owner and repository")
	}
	if strings.HasSuffix(strings.ToLower(parts[1]), ".git") {
		parts[1] = parts[1][:len(parts[1])-len(".git")]
	}
	for _, part := range parts {
		if !repositoryPart.MatchString(part) || part == "." || part == ".." {
			return githubRepo{}, errors.New("source_unreadable: invalid repository name")
		}
	}
	return githubRepo{parts[0], parts[1]}, nil
}
func (r githubRepo) request(ctx context.Context, client *http.Client, suffix, token string, limit int64) ([]byte, error) {
	return r.requestType(ctx, client, suffix, token, limit, "application/vnd.github+json")
}

func (r githubRepo) requestType(ctx context.Context, client *http.Client, suffix, token string, limit int64, accept string) ([]byte, error) {
	endpoint := "https://api.github.com/repos/" + r.owner + "/" + r.name
	if suffix != "" {
		endpoint += "/" + suffix
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		failed := errors.New("source_unreadable: request to GitHub failed")
		if _, refused := errors.AsType[redirectRefused](err); refused {
			return nil, failed
		}
		return nil, noAnswer{failed}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		failed := fmt.Errorf("source_unreadable: GitHub returned HTTP %d", resp.StatusCode)
		if asksToWait(resp) {
			return nil, noAnswer{failed}
		}
		return nil, notServed{resp.StatusCode, failed}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, noAnswer{errors.New("source_unreadable: reading the repository failed")}
	}
	if int64(len(data)) > limit {
		return nil, errors.New("source_too_large: repository response exceeded its limit")
	}
	return data, nil
}

// noAnswer is a request that GitHub did not answer. The same one can have an answer later.
type noAnswer struct{ error }

// notServed is an answer of GitHub that is not what was asked for.
type notServed struct {
	status int
	error
}

// asksToWait is an answer that says nothing about what was asked: GitHub has a fault, or
// has had enough requests for now, which it also says with a 403.
func asksToWait(resp *http.Response) bool {
	switch {
	case resp.StatusCode >= 500, resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusRequestTimeout:
		return true
	case resp.StatusCode == http.StatusForbidden:
		if resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return true
		}
		// One kind of limit is told by the message alone.
		message, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return err != nil || strings.Contains(strings.ToLower(string(message)), "rate limit")
	}
	return false
}

// redirectRefused is an answer: what was asked for stands somewhere else.
type redirectRefused string

func (r redirectRefused) Error() string { return string(r) }

func redirectRepository(u *url.URL) string {
	path := strings.TrimPrefix(u.EscapedPath(), "/")
	switch u.Host {
	case "api.github.com":
		var ok bool
		path, ok = strings.CutPrefix(path, "repos/")
		if !ok {
			return ""
		}
	case "codeload.github.com":
	default:
		return ""
	}
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 || !repositoryPart.MatchString(parts[0]) || !repositoryPart.MatchString(parts[1]) {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

func sourceClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil {
			return redirectRefused("unsupported repository download redirect")
		}
		original := via[0].URL
		if req.URL.Host == "release-assets.githubusercontent.com" {
			prefix := "/repos/" + redirectRepository(original) + "/releases/assets/"
			if !strings.HasPrefix(original.EscapedPath(), prefix) {
				return redirectRefused("unexpected release asset redirect")
			}
		} else {
			registered := redirectRepository(original)
			if registered == "" || !strings.EqualFold(registered, redirectRepository(req.URL)) {
				return redirectRefused("source repository moved; register its current address")
			}
		}
		if req.URL.Host != original.Host {
			req.Header.Del("Authorization")
		}
		return nil
	}}
}
func (r githubRepo) head(ctx context.Context, client *http.Client, ref, token string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	data, err := r.request(ctx, client, "commits/"+url.PathEscape(ref), token, 1<<20)
	if err != nil {
		return "", err
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if json.Unmarshal(data, &commit) != nil || !commitSHA.MatchString(commit.SHA) {
		return "", errors.New("source_unreadable: GitHub returned no valid commit")
	}
	return commit.SHA, nil
}
func (r githubRepo) archive(ctx context.Context, client *http.Client, version, token string, limit int64) ([]byte, error) {
	if !commitSHA.MatchString(version) {
		return nil, errors.New("source_unreadable: a snapshot requires an exact commit")
	}
	return r.request(ctx, client, "tarball/"+version, token, limit)
}

type sourceTree struct {
	fs.FS
	dir string
}

func (t *sourceTree) Close() error { return os.RemoveAll(t.dir) }
func snapshotTree(data []byte, limits packages.Limits) (tree *sourceTree, err error) {
	if limits.MaxFileCount <= 0 {
		limits.MaxFileCount = packages.DefaultMaxFileCount
	}
	if limits.MaxFileBytes <= 0 {
		limits.MaxFileBytes = packages.DefaultMaxFileBytes
	}
	if limits.MaxSourceBytes <= 0 {
		limits.MaxSourceBytes = packages.DefaultMaxSourceBytes
	}
	gzipReader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("source_unreadable: %w", err)
	}
	defer gzipReader.Close()
	dir, err := os.MkdirTemp("", "memql-source-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	src := tar.NewReader(gzipReader)
	var count int
	var total int64
	for {
		h, err := src.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := strings.TrimSuffix(h.Name, "/")
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") {
			return nil, errors.New("source_unreadable: invalid repository path")
		}
		file := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(file, 0700); err != nil {
				return nil, err
			}
			continue
		case tar.TypeReg, tar.TypeRegA:
		default:
			continue
		}
		count++
		if count > limits.MaxFileCount || h.Size < 0 || h.Size > limits.MaxFileBytes || h.Size > limits.MaxSourceBytes-total {
			return nil, errors.New("source_too_large: snapshot exceeds source limits")
		}
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			return nil, err
		}
		mode := os.FileMode(0600)
		if h.FileInfo().Mode()&0111 != 0 {
			mode |= 0100
		}
		f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return nil, err
		}
		_, copyErr := io.CopyN(f, src, h.Size)
		closeErr := f.Close()
		if copyErr != nil {
			return nil, copyErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		total += h.Size
	}
	// Validate the compressed trailer without expanding an unbounded tail.
	var trailing [1]byte
	if n, err := gzipReader.Read(trailing[:]); n != 0 || !errors.Is(err, io.EOF) {
		// git may pad its tar stream to a block boundary with zero bytes.
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		rest, err := io.ReadAll(io.LimitReader(gzipReader, 1<<16))
		if err != nil || len(rest) >= 1<<16 || trailing[0] != 0 || len(bytes.Trim(rest, "\x00")) != 0 {
			return nil, errors.New("source_unreadable: unexpected archive trailer")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	root := dir
	if len(entries) == 1 && entries[0].IsDir() {
		root = filepath.Join(dir, entries[0].Name())
	}
	return &sourceTree{FS: os.DirFS(root), dir: dir}, nil
}

// CanAutoConfirm compares the actions and destinations approved by the last
// successful deployment. A source-only change can reuse its approval.
func CanAutoConfirm(previous, next *packages.Report) bool {
	if previous == nil || next == nil || !previous.OK || !next.OK || len(previous.Deployables) == 0 || len(previous.Deployables) != len(next.Deployables) {
		return false
	}
	// Compare declared pipeline operations separately. SourceVersion is not
	// an operation, and the order the manifest lists deployables is immaterial.
	if previous.Manifest != nil || next.Manifest != nil {
		if previous.Manifest == nil || next.Manifest == nil || !reflect.DeepEqual(previous.Manifest.Pipeline, next.Manifest.Pipeline) {
			return false
		}
	}
	fingerprint := func(rep *packages.Report) string {
		entries := append([]packages.DeployableReport(nil), rep.Deployables...)
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
		for i := range entries {
			d := &entries[i]
			d.BuildPlan = ""
			if d.Deployment != nil {
				placement := *d.Deployment
				placement.Domains = append([]string(nil), placement.Domains...)
				sort.Strings(placement.Domains)
				d.Deployment = &placement
			}
			d.Assets = append([]packages.ManifestAsset(nil), d.Assets...)
			sort.Slice(d.Assets, func(i, j int) bool { return d.Assets[i].Path < d.Assets[j].Path })
		}
		data, _ := json.Marshal(entries)
		return string(data)
	}
	return fingerprint(previous) == fingerprint(next)
}

func snapshotKey(packageID, version string) (string, error) {
	if !strings.HasPrefix(packageID, "v1:deployables:package:") || path.Base(packageID) != packageID || strings.ContainsAny(packageID, "\\\x00\r\n") || !commitSHA.MatchString(version) {
		return "", errors.New("invalid package or snapshot version")
	}
	return "packages/snapshots/" + packageID + "/" + version + ".tar.gz", nil
}
