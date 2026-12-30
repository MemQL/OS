package workstation

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Progress conveys only what the local agent observed. It cannot create a
// verification result. The same attempt is tagged on the encrypted snapshot.
type Progress struct {
	ID         string `json:"id"`
	Machine    string `json:"machine"`
	Generation int    `json:"generation"`
	Epoch      int64  `json:"epoch"`
	Attempt    string `json:"attempt"`
	State      string `json:"state"`
}

var backupAttempt = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (v Progress) Valid() bool {
	return v.ID != "" && v.Machine != "" && v.Generation > 0 && v.Epoch >= 0 && backupAttempt.MatchString(v.Attempt) &&
		(v.State == "running" || v.State == "failed" || v.State == "waiting")
}

// Receipt carries only recovery evidence. The backup verifier is independent
// of the workstation. Neither a client assertion nor a mounted share suffices.
type Receipt struct {
	Workstation   string    `json:"workstation"`
	Attempt       string    `json:"attempt,omitempty"`
	Machine       string    `json:"machine"`
	Generation    int       `json:"generation"`
	Epoch         int64     `json:"epoch"`
	Target        string    `json:"target"`
	Snapshot      string    `json:"snapshot"`
	Scope         string    `json:"scope"`
	Files         int64     `json:"files"`
	ExpectedFiles int64     `json:"expectedFiles"`
	Bytes         int64     `json:"bytes"`
	Restored      string    `json:"restored"`
	CreatedAt     time.Time `json:"createdAt"`
	CheckedAt     time.Time `json:"checkedAt"`
	Integrity     bool      `json:"integrity"`
	Complete      bool      `json:"complete"`
	Separate      bool      `json:"separate"`
	Recovery      bool      `json:"recovery"`
	Final         bool      `json:"final"`
}

type Proof struct {
	Receipt   Receipt `json:"receipt"`
	Signature []byte  `json:"signature"`
}

// Destination binds the attestation to the immutable profile's backup policy.
func Destination(p Profile) string {
	raw, _ := json.Marshal(struct {
		Storage Storage
		Backup  Backup
	}{p.Storage, p.Backup})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func (r Receipt) message() []byte {
	b, err := json.Marshal(r)
	if err != nil {
		return nil
	}
	return append([]byte("memql.workstation.backup.v1\n"), b...)
}
func Attest(r Receipt, signer ed25519.PrivateKey) (Proof, error) {
	b := r.message()
	if len(signer) != ed25519.PrivateKeySize || b == nil {
		return Proof{}, errors.New("invalid attestation")
	}
	return Proof{Receipt: r, Signature: ed25519.Sign(signer, b)}, nil
}
func (p Proof) Signed(key ed25519.PublicKey) bool {
	b := p.Receipt.message()
	return b != nil && len(key) == ed25519.PublicKeySize && ed25519.Verify(key, b, p.Signature)
}

const (
	FinalLife   = 30 * time.Minute
	RegularLife = 25 * time.Hour
)

// BackupScope identifies an unordered selection of supported Restic roots.
// An empty or invalid selection never has a valid scope. This encoding is
// shared with the installer. The verifier checks the actual snapshot paths.
func BackupScope(names []string) string {
	if len(names) == 0 || len(names) > len(backupRoots) {
		return ""
	}
	names = slices.Clone(names)
	slices.Sort(names)
	for i, name := range names {
		if !slices.Contains(backupRoots[:], name) || i > 0 && name == names[i-1] {
			return ""
		}
	}
	sum := sha256.Sum256([]byte("memql-restic-v1\n" + strings.Join(names, "\n") + "\n"))
	return hex.EncodeToString(sum[:])
}

// v1 has seven fixed folder choices. The 127 nonempty selections have
// stable wire identifiers. Old receipts still work without exposing paths
// in Fleet, migrating the database or changing the signed message.
var backupRoots = [...]string{"Documents", "Desktop", "projects", "workbench-setup", "exports", "Pictures", "workspace"}

var scopeSets = sync.OnceValue(func() map[string]uint8 {
	sets := make(map[string]uint8, (1<<len(backupRoots))-1)
	for mask := 1; mask < 1<<len(backupRoots); mask++ {
		var names []string
		for i, name := range backupRoots {
			if mask&(1<<i) != 0 {
				names = append(names, name)
			}
		}
		sets[BackupScope(names)] = uint8(mask)
	}
	return sets
})

func covers(current, previous string) bool {
	if previous == "" || current == previous {
		return true
	}
	sets := scopeSets()
	old := sets[previous]
	return old != 0 && sets[current]&old == old
}

// Readiness returns the first reason why replacement is unsafe. A first
// baseline must itself have a verified scope and independently counted files.
func (r Receipt) Readiness(now time.Time, p Profile, baseline int64, scope string) string {
	if !r.Final {
		return "finalRequired"
	}
	return r.Health(now, p, baseline, scope)
}

// Health is useful between scheduled runs. Only Readiness can clear the
// recovery gate, which also requires a recent final snapshot.
func (r Receipt) Health(now time.Time, p Profile, baseline int64, scope string) string {
	lifetime := RegularLife
	if r.Final {
		lifetime = FinalLife
	}
	switch {
	case !p.Valid() || p.Backup.Mode == "none" || r.Target != Destination(p) || !r.Separate:
		return "destination"
	case r.Attempt != "" && !backupAttempt.MatchString(r.Attempt):
		return "attempt"
	case r.CreatedAt.IsZero() || r.CreatedAt.After(r.CheckedAt) || r.CheckedAt.After(now) || !now.Before(r.CreatedAt.Add(lifetime)):
		return "stale"
	case !r.Complete || !checksum.MatchString(r.Scope) || !covers(r.Scope, scope) || r.Files < 1 || r.Files < r.ExpectedFiles || r.ExpectedFiles < 1 || r.Bytes < 1 || r.Files < baseline-baseline/5:
		return "coverage"
	case !r.Integrity || !checksum.MatchString(r.Snapshot):
		return "integrity"
	case !r.Recovery || !checksum.MatchString(r.Restored):
		return "restore"
	}
	return ""
}
