package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MemQL/Engine/component/identity/webauthn"
	"github.com/fxamacker/cbor/v2"
)

const engineOrigin = "https://identity.example.test"

// newPasskey makes a passkey for origin: a P-256 key and a random credential id.
func newPasskey(t *testing.T, origin string) *Passkey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	rand.Read(id)
	return &Passkey{Origin: origin, CredentialID: id, key: key}
}

// created answers a registration challenge with a "none" attestation, as the
// authenticator that made the passkey did.
func created(t *testing.T, p *Passkey, challenge string) []byte {
	t.Helper()
	encode := func(v any) []byte {
		mode, err := cbor.CTAP2EncOptions().EncMode()
		if err != nil {
			t.Fatal(err)
		}
		b, err := mode.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	pub, err := p.key.PublicKey.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	point := pub.Bytes()         // 0x04 || X || Y
	attested := make([]byte, 16) // a zero AAGUID
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(p.CredentialID)))
	attested = append(attested, p.CredentialID...)
	attested = append(attested, encode(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:65]})...)
	attestation := encode(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": append(p.authenticatorData(passkeyFlags|0x40), attested...)})
	clientData, err := p.clientData("webauthn.create", challenge)
	if err != nil {
		t.Fatal(err)
	}
	credential, err := p.credential(map[string]any{
		"clientDataJSON":    b64url.EncodeToString(clientData),
		"attestationObject": b64url.EncodeToString(attestation),
		"transports":        []string{"internal"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return credential
}

// optionParts reads what an authenticator needs from the engine's options,
// exactly as a browser receives them.
func optionParts(t *testing.T, options any) (challenge string, userID []byte) {
	t.Helper()
	raw, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			User      *struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	if o.PublicKey.User != nil {
		if userID, err = base64.RawURLEncoding.DecodeString(o.PublicKey.User.ID); err != nil {
			t.Fatal(err)
		}
	}
	return o.PublicKey.Challenge, userID
}

// enrolled makes a passkey for origin and registers it with the engine's own
// ceremony. It returns the passkey and the row the engine stores for it.
func enrolled(t *testing.T, c *webauthn.Ceremony, origin string) (*Passkey, *webauthn.Row) {
	t.Helper()
	reg, err := c.BeginRegistration(&webauthn.User{Id: "owner", Name: "owner@example.test", DisplayName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	p := newPasskey(t, origin)
	challenge, userID := optionParts(t, reg.Options)
	p.UserHandle = userID
	cred, err := c.FinishRegistration(reg.ChallengeId, "owner", bytes.NewReader(created(t, p, challenge)))
	if err != nil {
		t.Fatalf("the engine refused the registration: %v", err)
	}
	return p, &webauthn.Row{ID: "i1", UserId: "owner", Active: true, CredentialId: cred.CredentialId, PublicKey: cred.PublicKey, SignCount: cred.SignCount,
		AAGUID: cred.AAGUID, Transports: cred.Transports, BackupEligible: cred.BackupEligible, BackupState: cred.BackupState}
}

func TestEngineSignsInWithThePasskey(t *testing.T) {
	c, err := webauthn.New(webauthn.Config{BaseURL: engineOrigin})
	if err != nil {
		t.Fatal(err)
	}
	p, row := enrolled(t, c, engineOrigin)
	lc, err := c.BeginLogin(webauthn.OAuthContext{ClientId: "memql-operator", RedirectURI: "http://127.0.0.1:7421/callback", State: "s", CodeChallenge: "x", CodeChallengeMethod: "S256"})
	if err != nil {
		t.Fatal(err)
	}
	challenge, _ := optionParts(t, lc.Options)
	asserted, err := p.Assert(challenge)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.FinishLogin(lc.ChallengeId, bytes.NewReader(asserted), func(id string) (*webauthn.Row, error) {
		if id != row.CredentialId {
			return nil, nil
		}
		return row, nil
	})
	if err != nil {
		t.Fatalf("the engine refused the sign-in: %v", err)
	}
	if got.SignCount != 1 {
		t.Errorf("sign count %d, want 1", got.SignCount)
	}
}

func TestPasskeyFileIsPrivateAndRoundTrips(t *testing.T) {
	p := newPasskey(t, engineOrigin)
	p.UserHandle = []byte("owner")
	p.SignCount = 7
	dir := t.TempDir()
	path := filepath.Join(dir, "x.json")
	if err := p.Save(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the file has mode %v, want %v", info.Mode().Perm(), os.FileMode(0o600))
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".*")); len(leftovers) != 0 {
		t.Errorf("temporary files left behind: %v", leftovers)
	}
	loaded, err := LoadPasskey(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Origin != p.Origin || !bytes.Equal(loaded.CredentialID, p.CredentialID) || !bytes.Equal(loaded.UserHandle, p.UserHandle) || loaded.SignCount != 7 {
		t.Errorf("loaded %+v, saved %+v", loaded, p)
	}
	if !loaded.key.Equal(p.key) {
		t.Error("the loaded private key differs from the saved one")
	}
}

func TestSignCountPersistsAcrossRuns(t *testing.T) {
	p := newPasskey(t, engineOrigin)
	for _, challenge := range []string{"first", "second"} {
		if _, err := p.Assert(challenge); err != nil {
			t.Fatal(err)
		}
	}
	if p.SignCount != 2 {
		t.Fatalf("sign count %d after two assertions, want 2", p.SignCount)
	}
	path := filepath.Join(t.TempDir(), "k.json")
	if err := p.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPasskey(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SignCount != 2 {
		t.Fatalf("loaded sign count %d, want 2", loaded.SignCount)
	}
	if _, err := loaded.Assert("third"); err != nil {
		t.Fatal(err)
	}
	if loaded.SignCount != 3 {
		t.Errorf("sign count %d after the next run's assertion, want 3", loaded.SignCount)
	}
}

// writeKeyFile writes a passkey file field by field, by the names the files
// owners already hold have.
func writeKeyFile(t *testing.T, path string, fields map[string]any) {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func keyFields(t *testing.T, p *Passkey) map[string]any {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(p.key)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"version": 1, "origin": p.Origin, "credentialId": base64.RawURLEncoding.EncodeToString(p.CredentialID),
		"userHandle": base64.RawURLEncoding.EncodeToString(p.UserHandle), "privateKey": base64.StdEncoding.EncodeToString(der), "signCount": p.SignCount,
	}
}

// Nothing here makes a passkey file, so the ones owners already hold must
// keep loading.
func TestLoadsTheFilesOwnersAlreadyHold(t *testing.T) {
	p := newPasskey(t, engineOrigin)
	p.UserHandle, p.SignCount = []byte("owner"), 41
	path := filepath.Join(t.TempDir(), "identity.example.test.json")
	writeKeyFile(t, path, keyFields(t, p))
	got, err := LoadPasskey(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Origin != engineOrigin || !bytes.Equal(got.CredentialID, p.CredentialID) || string(got.UserHandle) != "owner" || got.SignCount != 41 || !got.key.Equal(p.key) {
		t.Errorf("loaded %+v, want %+v", got, p)
	}
}

func TestLoadPasskeyRefusesFilesItCannotUse(t *testing.T) {
	p := newPasskey(t, engineOrigin)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaDER, _ := x509.MarshalPKCS8PrivateKey(rsaKey)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	p384DER, _ := x509.MarshalPKCS8PrivateKey(p384)
	dir := t.TempDir()
	for name, change := range map[string]func(map[string]any){
		"another version": func(f map[string]any) { f["version"] = 2 },
		"an RSA key":      func(f map[string]any) { f["privateKey"] = base64.StdEncoding.EncodeToString(rsaDER) },
		"a P-384 key":     func(f map[string]any) { f["privateKey"] = base64.StdEncoding.EncodeToString(p384DER) },
		"no origin host":  func(f map[string]any) { f["origin"] = "identity" },
		"no credential":   func(f map[string]any) { f["credentialId"] = "" },
		"an extra field":  func(f map[string]any) { f["note"] = "x" },
	} {
		fields := keyFields(t, p)
		change(fields)
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
		writeKeyFile(t, path, fields)
		if _, err := LoadPasskey(path); err == nil {
			t.Errorf("loaded a file with %s", name)
		}
	}
}

func TestKeyPathIsPerAddress(t *testing.T) {
	t.Setenv("HOME", "/h")
	got, err := KeyPath(engineOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/h/Library/Application Support/memql-owner/identity.example.test.json"; got != want {
		t.Errorf("KeyPath = %q, want %q", got, want)
	}
	if _, err := KeyPath("identity"); err == nil {
		t.Error("accepted an address without a host")
	}
}
