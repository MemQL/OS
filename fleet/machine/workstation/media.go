package workstation

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The boot catalog and filesystem never change. Only a fixed, aligned file
// extent is overlaid. A manifest is public routing data, never authority.
const SlotSize = 16384
const slotMagic = "MEMQL-WORKSTATION-1\n"
const maxImage = 32 << 30

var (
	ErrMedia    = errors.New("invalid workstation media")
	opaqueID    = regexp.MustCompile(`^[A-Za-z0-9_-]{24}$`)
	releaseName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,63}$`)
	checksum    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	hostOrdinal = regexp.MustCompile(`^[0-9]{3,5}$`)
)

// Bootstrap is signed by the issuing instance. Keep all fields comparable.
// A public key supplied by a bootstrap itself must never be trusted.
type Bootstrap struct {
	Version    int       `json:"version"`
	Origin     string    `json:"origin"`
	ID         string    `json:"id"`
	Generation int       `json:"generation"`
	Platform   string    `json:"platform"`
	Arch       string    `json:"arch"`
	Hostname   string    `json:"hostname"`
	ProfileID  string    `json:"profileId"`
	Revision   int       `json:"revision"`
	Network    Network   `json:"network"`
	Release    string    `json:"release"`
	ExpiresAt  time.Time `json:"expiresAt"`
	BaseSHA256 string    `json:"baseSHA256"`
	Size       int64     `json:"size"`
	Offset     int64     `json:"offset"`
}

func Origin(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && s == "https://"+u.Host && validHost(u.Hostname()) && u.User == nil && !strings.HasSuffix(u.Host, ":")
}

func bounds(size, offset int64) bool {
	return size <= maxImage && offset >= 32768 && size >= offset && offset%2048 == 0 && size-offset >= SlotSize
}

func (b Bootstrap) valid() bool {
	p := Default()
	p.Network = b.Network
	seq := strings.TrimPrefix(b.Hostname, "lnx-x64-")
	return b.Version == 1 && Origin(b.Origin) && opaqueID.MatchString(b.ID) && b.Generation > 0 &&
		b.Platform == "linux" && b.Arch == "x64" && seq != b.Hostname && hostOrdinal.MatchString(seq) && seq != "000" &&
		profileID.MatchString(b.ProfileID) && b.Revision > 0 && p.Valid() && !b.ExpiresAt.IsZero() &&
		releaseName.MatchString(b.Release) && checksum.MatchString(b.BaseSHA256) && bounds(b.Size, b.Offset)
}

func Blank() []byte {
	slot := make([]byte, SlotSize)
	copy(slot, slotMagic)
	return slot
}

// Sign uses a domain separator and covers every padding byte.
func Sign(b Bootstrap, signer ed25519.PrivateKey) ([]byte, error) {
	if !b.valid() || len(signer) != ed25519.PrivateKeySize {
		return nil, ErrMedia
	}
	raw, err := json.Marshal(b)
	slot := Blank()
	payload := slot[:SlotSize-ed25519.SignatureSize]
	if err != nil || len(raw) > len(payload)-len(slotMagic) {
		return nil, ErrMedia
	}
	copy(payload[len(slotMagic):], raw)
	copy(slot[len(payload):], ed25519.Sign(signer, payload))
	return slot, nil
}

func Verify(slot []byte, key ed25519.PublicKey, now time.Time) (Bootstrap, error) {
	var b Bootstrap
	if len(slot) != SlotSize || len(key) != ed25519.PublicKeySize || !bytes.HasPrefix(slot, []byte(slotMagic)) {
		return b, ErrMedia
	}
	payload := slot[:SlotSize-ed25519.SignatureSize]
	if !ed25519.Verify(key, payload, slot[len(payload):]) || !Strict(bytes.TrimRight(payload[len(slotMagic):], "\x00"), &b) || !b.valid() || !now.Before(b.ExpiresAt) {
		return Bootstrap{}, ErrMedia
	}
	return b, nil
}

type overlaid struct {
	original io.ReaderAt
	offset   int64
	slot     []byte
}

func (o overlaid) ReadAt(p []byte, off int64) (int, error) {
	// Preserve the underlying read's EOF and any I/O failure.
	n, err := o.original.ReadAt(p, off)
	start := max(off, o.offset)
	end := min(off+int64(n), o.offset+SlotSize)
	if end > start {
		copy(p[start-off:end-off], o.slot[start-o.offset:end-o.offset])
	}
	return n, err
}

// Overlay produces a seekable streaming view suitable for HTTP ranges.
// One download uses O(SlotSize) extra memory, irrespective of ISO size.
func Overlay(base io.ReaderAt, size, offset int64, slot []byte) (*io.SectionReader, error) {
	if !bounds(size, offset) || len(slot) != SlotSize || base == nil {
		return nil, ErrMedia
	}
	return io.NewSectionReader(overlaid{base, offset, bytes.Clone(slot)}, 0, size), nil
}

func SHA256(r io.Reader, size int64) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil || n != size {
		return "", ErrMedia
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func CheckBase(r io.ReaderAt, size, offset int64, want string) bool {
	if r == nil || !bounds(size, offset) || !checksum.MatchString(want) {
		return false
	}
	slot := make([]byte, SlotSize)
	if _, err := r.ReadAt(slot, offset); err != nil || !bytes.Equal(slot, Blank()) {
		return false
	}
	actual, err := SHA256(io.NewSectionReader(r, 0, size), size)
	return err == nil && actual == want
}

// Matches checks the image behind an already verified slot. Restoring the
// blank in memory avoids self-referential hashes and never writes to the USB.
func (b Bootstrap) Matches(r io.ReaderAt) bool {
	view, err := Overlay(r, b.Size, b.Offset, Blank())
	if err != nil {
		return false
	}
	sum, err := SHA256(view, b.Size)
	return err == nil && sum == b.BaseSHA256
}

// ReleaseName checks the immutable image version used by a deployment.
func ReleaseName(name string) bool { return releaseName.MatchString(name) }
