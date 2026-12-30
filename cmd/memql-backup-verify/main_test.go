package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	ws "github.com/MemQL/OS/fleet/machine/workstation"
)

func example(t *testing.T) (policy, time.Time, []string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	d := ws.Device{ID: "ABCDEFGHIJKLMNOPQRSTUVWX", Machine: "abcdefghijklmnopqrstuvwx", Hostname: "lnx-x64-001", Generation: 2, Epoch: 3, Paused: true, Profile: ws.Default()}
	d.Profile.Storage = ws.Storage{Mode: "nas", Host: "nas.example.test", Share: "protected"}
	d.Profile.Backup = ws.Backup{Mode: "restic", Required: true}
	p := policy{Device: d, Roots: []string{"projects"}, Snapshot: strings.Repeat("a", 64), ExpectedFiles: 1, ExpectedBytes: 6, Sample: "projects/report", SampleSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("sample"))), Final: true}
	return p, now, []string{"memql-restic-v1", "machine-" + d.Machine, "id-" + d.ID, "gen-2", "epoch-3", "scope-" + ws.BackupScope(p.Roots), "attempt-" + strings.Repeat("f", 32), "final"}
}

func TestIndependentEvidence(t *testing.T) {
	p, now, tags := example(t)
	fail := ""
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if fail == args[0] {
			return nil, errors.New("read failed")
		}
		switch args[0] {
		case "check":
			if len(args) != 2 || args[1] != "--read-data" {
				t.Fatal("partial integrity check")
			}
			return nil, nil
		case "snapshots":
			return json.Marshal([]any{map[string]any{"id": p.Snapshot, "hostname": p.Device.Hostname, "time": now.Add(-time.Minute), "tags": tags, "paths": []string{"/home/operator/projects"}}})
		case "ls":
			return []byte("{\"struct_type\":\"snapshot\"}\n{\"struct_type\":\"node\",\"type\":\"file\",\"size\":6,\"path\":\"/projects/report\"}\n"), nil
		case "dump":
			if len(args) != 3 || args[2] != "/projects/report" {
				t.Fatal("wrong sample")
			}
			return []byte("sample"), nil
		}
		panic("command")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	r, e := verify(t.Context(), p, run, func() time.Time { return now })
	proof, err := ws.Attest(r, priv)
	if e != nil || err != nil || !proof.Signed(pub) || r.Readiness(now, p.Device.Profile, 0, "") != "" || r.Files != 1 || r.Bytes != 6 || r.Target != ws.Destination(p.Device.Profile) || r.Restored != p.SampleSHA256 || r.Attempt != strings.Repeat("f", 32) {
		t.Fatalf("invalid receipt %v %+v", e, r)
	}
	reject := func(p policy) {
		t.Helper()
		if _, err := verify(t.Context(), p, run, func() time.Time { return now }); err == nil {
			t.Fatal("untrusted evidence accepted")
		}
	}
	for _, op := range []string{"check", "dump", "ls", "snapshots"} {
		fail = op
		reject(p)
	}
	fail = ""
	for _, alter := range []func(*policy){
		func(v *policy) { v.Device.Epoch++ }, func(v *policy) { v.Device.Generation++ },
		func(v *policy) { v.Device.Paused = false }, func(v *policy) { v.Device.Machine = strings.Repeat("x", 24) },
		func(v *policy) { v.Device.ID = "bad" }, func(v *policy) { v.ExpectedFiles++ }, func(v *policy) { v.ExpectedBytes++ },
		func(v *policy) { v.Snapshot = "latest" }, func(v *policy) { v.Sample = "../secret" },
		func(v *policy) { v.SampleSHA256 = strings.Repeat("3", 64) }, func(v *policy) { v.Roots = []string{"Downloads"} },
	} {
		v := p
		alter(&v)
		reject(v)
	}
	if _, err := verify(t.Context(), p, run, func() time.Time { return now.Add(time.Hour) }); err == nil {
		t.Fatal("old snapshot")
	}
}

func TestCredentialSourcesAndMount(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "empty")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if _, e := readPipe(f, 32); e == nil {
		t.Fatal("regular credential file")
	}
	r, w, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	w.Write([]byte("short"))
	w.Close()
	if data, e := readPipe(r, 32); e != nil || string(data) != "short" {
		t.Fatal("pipe", e)
	}
	p, _, _ := example(t)
	valid := mountInfo{Source: "//nas.example.test/protected", Target: "/mnt/backups", FSType: "cifs", Options: "ro,seal,nodev,noexec,nosuid"}
	if !matchesMount(p, "/mnt/backups", valid) {
		t.Fatal("mount")
	}
	for _, field := range []*string{&valid.Source, &valid.Target, &valid.FSType, &valid.Options} {
		saved := *field
		*field = "bad"
		if matchesMount(p, "/mnt/backups", valid) {
			t.Fatal("wrong destination")
		}
		*field = saved
	}
}
