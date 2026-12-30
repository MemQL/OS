package workstation

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"
)

func TestSupportedBackupScopes(t *testing.T) {
	if len(backupRoots) != 7 || len(scopeSets()) != 127 {
		t.Fatal("a new backup selection requires a versioned review")
	}
	for _, invalid := range [][]string{nil, {"projects", "projects"}, {"workspace", ".ssh"}, {"Projects"}, {"projects\nexports"}} {
		if BackupScope(invalid) != "" {
			t.Fatalf("unexpected selection %q", invalid)
		}
	}
	a := BackupScope([]string{"projects", "Documents"})
	if a != "93eca25b85a72cdb8c30bdfc4d9069007016752e8577c6941e60adcb39106924" ||
		BackupScope([]string{"Documents", "projects"}) != a {
		t.Fatal("selection does not match the workstation")
	}
	for current, selected := range scopeSets() {
		for prior, required := range scopeSets() {
			if covers(current, prior) != (selected|required == selected) {
				t.Fatalf("from %d to %d", required, selected)
			}
		}
	}
}

func TestRecoveryRequiresIndependentProof(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC().Truncate(time.Second)
	p := Default()
	p.Storage = Storage{Mode: "local"}
	p.Backup = Backup{"restic", true}
	receipt := Receipt{Workstation: "0123456789abcdEFGHIJ_z--", Machine: "device", Generation: 1, Epoch: 3, Target: Destination(p), Scope: strings.Repeat("b", 64), Snapshot: strings.Repeat("a", 64), Files: 1100, ExpectedFiles: 1100, Bytes: 8000, Restored: strings.Repeat("c", 64), CreatedAt: now.Add(-time.Minute), CheckedAt: now, Integrity: true, Complete: true, Separate: true, Recovery: true, Final: true}
	proof, err := Attest(receipt, priv)
	if err != nil || !proof.Signed(pub) || proof.Signed(other) {
		t.Fatal("trust", err)
	}
	if receipt.Readiness(now, p, 1100, "") != "" {
		t.Fatal("valid rejected")
	}
	regular := receipt
	regular.Final = false
	if regular.Health(now.Add(23*time.Hour), p, 1100, "") != "" || regular.Readiness(now, p, 1100, "") != "finalRequired" || regular.Health(now.Add(25*time.Hour), p, 1100, "") != "stale" {
		t.Fatal("normal snapshot health must not authorize replacement")
	}
	// These are the installer's v1 digests. A new verified selection
	// can add folders, but can never drop or substitute one.
	const projects = "2dbe5acea94e9eff01ca7001d72d8a03fac879bcc091d36b40a3b582ff02ab80"
	const both = "93eca25b85a72cdb8c30bdfc4d9069007016752e8577c6941e60adcb39106924"
	const otherPair = "1957f43ce339396c7713662977c867d5d2edaba8f7afb9e2df37485170c574eb"
	const all = "3e0289565c3ae8e12cd410520d7cdca89d9a58ee92def2dcc29ffb6ab0f0a43a"
	for _, step := range []struct {
		old, next, reason string
	}{
		{projects, both, ""}, {both, all, ""}, {both, both, ""},
		{both, projects, "coverage"}, {both, otherPair, "coverage"},
		{receipt.Scope, both, "coverage"}, {both, receipt.Scope, "coverage"},
	} {
		next := receipt
		next.Scope = step.next
		if got := next.Readiness(now, p, 1100, step.old); got != step.reason {
			t.Errorf("from %.8s to %.8s got %q, want %q", step.old, step.next, got, step.reason)
		}
		if next.Health(now, p, 2000, step.old) != "coverage" {
			t.Fatal("changing the folders weakened the file count guard")
		}
	}
	proof.Receipt.Files = 52
	if proof.Signed(pub) {
		t.Fatal("modified")
	}
	for _, change := range []func(*Receipt){
		func(r *Receipt) { r.Files = 52 }, func(r *Receipt) { r.Scope = "" }, func(r *Receipt) { r.Complete = false },
		func(r *Receipt) { r.CheckedAt = now.Add(-time.Hour) }, func(r *Receipt) { r.CreatedAt = now.Add(time.Minute) },
		func(r *Receipt) { r.Recovery = false }, func(r *Receipt) { r.Integrity = false }, func(r *Receipt) { r.Restored = "" },
		func(r *Receipt) { r.Separate = false }, func(r *Receipt) { r.Target = "wrong" }, func(r *Receipt) { r.Final = false },
	} {
		r := receipt
		change(&r)
		if r.Readiness(now, p, 1100, receipt.Scope) == "" {
			t.Errorf("unsafe %+v", r)
		}
	}
	if receipt.Readiness(now.Add(40*time.Minute), p, 0, "") == "" || receipt.Readiness(now, p, 2000, "") == "" || receipt.Readiness(now, p, 0, "wrong") == "" {
		t.Fatal("age or baseline")
	}
}
