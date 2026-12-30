package workstation

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"
)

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
