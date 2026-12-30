package workstation

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestMedia(t *testing.T) {
	good, private, _ := ed25519.GenerateKey(rand.Reader)
	wrong, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC().Truncate(time.Second)
	b := Bootstrap{Version: 1, Origin: "https://fleet.example.test", ID: "0123456789abcdEFGHIJ_z--", Generation: 1, Platform: "linux", Arch: "x64", Hostname: "lnx-x64-001", ProfileID: "standard", Revision: 1, Network: Network{Mode: "ethernet"}, Release: "ubuntu-1", ExpiresAt: now.Add(time.Hour)}
	const offset = 65536
	data := bytes.Repeat([]byte("x"), offset+SlotSize+2048)
	copy(data[offset:], Blank())
	b.Offset, b.Size = offset, int64(len(data))
	b.BaseSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	reader := bytes.NewReader(data)
	if !CheckBase(reader, b.Size, b.Offset, b.BaseSHA256) {
		t.Fatal("base")
	}
	for _, c := range []struct {
		n, o int64
		sum  string
	}{{b.Size, 0, b.BaseSHA256}, {b.Size - 1, b.Offset, b.BaseSHA256}, {b.Size, b.Offset + 1, b.BaseSHA256}, {b.Size, b.Offset + 2048, b.BaseSHA256}, {b.Size, b.Offset, ""}} {
		if CheckBase(reader, c.n, c.o, c.sum) {
			t.Errorf("accepted %+v", c)
		}
	}
	if _, err := Sign(b, nil); err == nil {
		t.Fatal("missing signer")
	}
	slot, err := Sign(b, private)
	if err != nil || len(slot) != SlotSize {
		t.Fatal(err, len(slot))
	}
	iso, err := Overlay(reader, b.Size, b.Offset, slot)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(iso)
	if err != nil || len(got) != len(data) {
		t.Fatal(err)
	}
	// Range requests crossing either edge serve the same bytes as a complete download.
	for _, o := range []int64{0, offset - 16, offset, offset + SlotSize - 9, b.Size - 1} {
		if _, err := iso.Seek(o, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(iso)
		if err != nil || !bytes.Equal(out, got[o:]) {
			t.Fatalf("offset %d", o)
		}
	}
	v, err := Verify(slot, good, now)
	if err != nil || v != b || !v.Matches(bytes.NewReader(got)) {
		t.Fatal("signature or content", err, v)
	}
	for _, i := range []int{0, offset, offset + SlotSize - 1, len(got) - 1} {
		got[i] ^= 1
		s := got[offset : offset+SlotSize]
		if parsed, e := Verify(s, good, now); e == nil && parsed.Matches(bytes.NewReader(got)) {
			t.Fatalf("modified byte %d", i)
		}
		got[i] ^= 1
	}
	if _, err = Verify(slot, wrong, now); err == nil {
		t.Fatal("wrong signer")
	}
	if _, err = Verify(slot, good, b.ExpiresAt); err == nil {
		t.Fatal("expired")
	}
	for _, origin := range []string{"http://fleet.example.test", "https://user@fleet.example.test", "https://fleet.example.test/extra", "https://fleet.example.test?x", "https://localhost", "https://fleet.example.test#x"} {
		b.Origin = origin
		if _, err := Sign(b, private); err == nil {
			t.Errorf("signed %s", origin)
		}
	}
}
