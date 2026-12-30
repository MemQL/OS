// Command memql-backup-verify verifies a snapshot on an independent Linux
// recovery host. Its input is trusted operator policy. Never expose this
// program to an HTTP caller or let a workstation supply its own policy.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
)

var refused = errors.New("recovery verification failed")
var ident = regexp.MustCompile(`^[a-zA-Z0-9_-]{24}$`)
var host = regexp.MustCompile(`^lnx-x64-[0-9]{3,5}$`)
var sum = regexp.MustCompile(`^[0-9a-f]{64}$`)
var roots = []string{"Documents", "Desktop", "projects", "workbench-setup", "exports", "Pictures", "workspace"}

type policy struct {
	Device        ws.Device `json:"device"`
	Snapshot      string    `json:"snapshot"`
	Roots         []string  `json:"roots"`
	ExpectedFiles int64     `json:"expectedFiles"`
	ExpectedBytes int64     `json:"expectedBytes"`
	Sample        string    `json:"sample"`
	SampleSHA256  string    `json:"sampleSHA256"`
	Final         bool      `json:"final"`
}

func scope(names []string) string {
	names = slices.Clone(names)
	slices.Sort(names)
	return fmt.Sprintf("%x", sha256.Sum256([]byte("memql-restic-v1\n"+strings.Join(names, "\n")+"\n")))
}

func (p policy) valid() bool {
	d := p.Device
	if !d.Profile.Supports("linux") || d.Profile.Backup.Mode != "restic" ||
		!ident.MatchString(d.ID) || !ident.MatchString(d.Machine) || !host.MatchString(d.Hostname) ||
		d.Generation < 1 || d.Epoch < 0 || p.Final && (!d.Paused || d.Epoch < 1) || len(p.Roots) == 0 || p.ExpectedFiles < 1 || p.ExpectedBytes < 1 ||
		!sum.MatchString(p.SampleSHA256) || !sum.MatchString(p.Snapshot) || len(p.Sample) > 1000 ||
		!filepath.IsLocal(p.Sample) || path.Clean(p.Sample) != p.Sample || strings.ContainsAny(p.Sample, "\r\n\\\x00") {
		return false
	}
	for i, r := range p.Roots {
		if !slices.Contains(roots, r) || slices.Contains(p.Roots[:i], r) {
			return false
		}
	}
	root, _, found := strings.Cut(p.Sample, "/")
	return found && slices.Contains(p.Roots, root)
}

type runCmd func(context.Context, ...string) ([]byte, error)

func verify(ctx context.Context, p policy, run runCmd, now func() time.Time) (ws.Receipt, error) {
	var zero ws.Receipt
	if !p.valid() {
		return zero, refused
	}
	d := p.Device
	info, err := run(ctx, "snapshots", p.Snapshot)
	var found []struct {
		ID, Hostname string
		Time         time.Time
		Tags, Paths  []string
	}
	if err != nil || json.Unmarshal(info, &found) != nil || len(found) != 1 || found[0].ID != p.Snapshot || found[0].Hostname != d.Hostname {
		return zero, refused
	}
	snap := found[0]
	names := []string{}
	for _, f := range snap.Paths {
		names = append(names, path.Base(f))
	}
	slices.Sort(names)
	want := slices.Clone(p.Roots)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		return zero, refused
	}
	label := "regular"
	if p.Final {
		label = "final"
	}
	for _, key := range []string{"memql-restic-v1", "id-" + d.ID, "machine-" + d.Machine, fmt.Sprintf("gen-%d", d.Generation),
		fmt.Sprintf("epoch-%d", d.Epoch), "scope-" + scope(names), label} {
		if !slices.Contains(snap.Tags, key) {
			return zero, refused
		}
	}
	var attempt string
	for _, t := range snap.Tags {
		if a, ok := strings.CutPrefix(t, "attempt-"); ok {
			if a == "" || attempt != "" {
				return zero, refused
			}
			attempt = a
		}
	}
	if _, err = run(ctx, "check", "--read-data"); err != nil {
		return zero, refused
	}
	contents, err := run(ctx, "ls", p.Snapshot)
	if err != nil {
		return zero, refused
	}
	files, size := int64(0), int64(0)
	sampleSize := int64(0)
	seen := map[string]bool{}
	stream := json.NewDecoder(bytes.NewReader(contents))
	for {
		var node struct {
			Type, Path string
			Size       int64
		}
		err = stream.Decode(&node)
		if err == io.EOF {
			break
		}
		if err != nil {
			return zero, refused
		}
		if node.Type == "" || node.Type == "dir" || node.Type == "symlink" {
			continue
		}
		name, ok := strings.CutPrefix(node.Path, "/")
		if !ok || node.Type != "file" || path.Clean(name) != name || !filepath.IsLocal(name) || node.Size < 0 || node.Size > p.ExpectedBytes-size || seen[name] || files >= p.ExpectedFiles {
			return zero, refused
		}
		root, _, ok := strings.Cut(name, "/")
		if !ok || !slices.Contains(names, root) {
			return zero, refused
		}
		seen[name] = true
		files++
		size += node.Size
		if name == p.Sample {
			sampleSize = node.Size
		}
	}
	if files != p.ExpectedFiles || size != p.ExpectedBytes || sampleSize < 1 || sampleSize > 8<<20 {
		return zero, refused
	}
	sample, err := run(ctx, "dump", p.Snapshot, "/"+p.Sample)
	defer clear(sample)
	if err != nil || int64(len(sample)) != sampleSize {
		return zero, refused
	}
	h := sha256.Sum256(sample)
	if hex.EncodeToString(h[:]) != p.SampleSHA256 {
		return zero, refused
	}
	checked := now().UTC()
	receipt := ws.Receipt{Workstation: d.ID, Machine: d.Machine, Attempt: attempt, Generation: d.Generation, Epoch: d.Epoch, Target: ws.Destination(d.Profile),
		Snapshot: p.Snapshot, Scope: scope(names), Files: files, ExpectedFiles: p.ExpectedFiles, Bytes: size, Restored: p.SampleSHA256,
		CreatedAt: snap.Time.UTC(), CheckedAt: checked, Integrity: true, Complete: true, Separate: true, Recovery: true, Final: p.Final}
	if receipt.Health(checked, d.Profile, 0, "") != "" {
		return zero, refused
	}
	return receipt, nil
}

type mountInfo struct{ Source, Target, FSType, Options string }

func matchesMount(p policy, root string, m mountInfo) bool {
	s := p.Device.Profile.Storage
	opts := strings.Split(m.Options, ",")
	if m.Target != root || !slices.Contains(opts, "nodev") || !slices.Contains(opts, "noexec") || !slices.Contains(opts, "nosuid") {
		return false
	}
	switch s.Mode {
	case "nas":
		return m.FSType == "cifs" && m.Source == "//"+s.Host+"/"+s.Share && slices.Contains(opts, "seal")
	case "local":
		return strings.HasPrefix(m.Source, "/dev/") && slices.Contains([]string{"ext4", "xfs", "btrfs"}, m.FSType)
	}
	return false
}

func repository(ctx context.Context, root string, p policy) (string, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == "/" || !p.valid() {
		return "", refused
	}
	repo := filepath.Join(root, "workstations", p.Device.ID, "restic")
	real, err := filepath.EvalSymlinks(repo)
	if err != nil || real != repo {
		return "", refused
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/findmnt", "-J", "-o", "TARGET,SOURCE,FSTYPE,OPTIONS", "-T", repo)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	data, err := cmd.Output()
	var mounts struct{ Filesystems []mountInfo }
	if err != nil || json.Unmarshal(data, &mounts) != nil || len(mounts.Filesystems) != 1 || !matchesMount(p, root, mounts.Filesystems[0]) {
		return "", refused
	}
	return repo, nil
}

func readPipe(f *os.File, max int64) ([]byte, error) {
	if f == nil {
		return nil, refused
	}
	st, err := f.Stat()
	if err != nil || st.Mode()&os.ModeNamedPipe == 0 {
		return nil, refused
	}
	raw, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || len(raw) == 0 || int64(len(raw)) > max {
		clear(raw)
		return nil, refused
	}
	return raw, nil
}

type bounded struct {
	b     bytes.Buffer
	limit int
}

func (out *bounded) Write(v []byte) (int, error) {
	if len(v) > out.limit-out.b.Len() {
		return 0, refused
	}
	return out.b.Write(v)
}

func restic(binary, repo string, password []byte) runCmd {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		command := append([]string{"--repo", repo, "--no-cache", "--no-lock", "--json", "--password-file", "/dev/stdin"}, args...)
		cmd := exec.CommandContext(ctx, binary, command...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
		cmd.Stdin = bytes.NewReader(password)
		output := &bounded{limit: 256 << 20}
		cmd.Stdout = output
		if err := cmd.Run(); err != nil {
			return nil, refused
		}
		return output.b.Bytes(), nil
	}
}

func execute(ctx context.Context, root string, signer, recovery *os.File) error {
	if runtime.GOOS != "linux" || os.Geteuid() == 0 {
		return refused
	}
	var p policy
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 16385))
	if err != nil || !ws.Strict(data, &p) || !p.valid() {
		return refused
	}
	local, err := os.Hostname()
	if err != nil || strings.EqualFold(strings.Split(local, ".")[0], p.Device.Hostname) {
		return refused
	}
	repo, err := repository(ctx, root, p)
	if err != nil {
		return refused
	}
	password, err := readPipe(recovery, 4096)
	if err != nil {
		return refused
	}
	defer clear(password)
	if len(bytes.TrimSpace(password)) == 0 || bytes.Contains(bytes.TrimSuffix(password, []byte("\n")), []byte("\n")) {
		return refused
	}
	r, err := verify(ctx, p, restic("/usr/bin/restic", repo, password), time.Now)
	if err != nil {
		return refused
	}
	if again, e := repository(ctx, root, p); e != nil || again != repo {
		return refused
	}
	seed, err := readPipe(signer, ed25519.SeedSize)
	defer clear(seed)
	if err != nil || len(seed) != ed25519.SeedSize {
		return refused
	}
	private := ed25519.NewKeyFromSeed(seed)
	defer clear(private)
	proof, err := ws.Attest(r, private)
	if err != nil {
		return refused
	}
	return json.NewEncoder(os.Stdout).Encode(proof)
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
	defer cancel()
	if len(os.Args) != 2 || execute(ctx, os.Args[1], os.NewFile(3, "signer"), os.NewFile(4, "recovery")) != nil {
		fmt.Fprintln(os.Stderr, refused)
		os.Exit(1)
	}
}
