package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

// Passkey is a software authenticator: an ES256 key pair kept in a private
// file on this machine. It answers the identity service's WebAuthn assertion
// the way a platform authenticator does.
type Passkey struct {
	Origin       string // the identity service, e.g. https://identity.example.test
	CredentialID []byte
	UserHandle   []byte
	SignCount    uint32
	key          *ecdsa.PrivateKey
}

// Flags: user present and verified, backup eligible and backed up.
const passkeyFlags = 0x01 | 0x04 | 0x08 | 0x10

var b64url = base64.RawURLEncoding

// rpID is the relying-party id the identity service derives from its own
// address: the host, without a port.
func rpID(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("%q is not an identity service address", origin)
	}
	return u.Hostname(), nil
}

// RPID is the host of Origin.
func (p *Passkey) RPID() string {
	host, _ := rpID(p.Origin)
	return host
}

func (p *Passkey) authenticatorData(flags byte) []byte {
	rp := sha256.Sum256([]byte(p.RPID()))
	return binary.BigEndian.AppendUint32(append(rp[:], flags), p.SignCount)
}

func (p *Passkey) clientData(kind, challenge string) ([]byte, error) {
	return json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": p.Origin, "crossOrigin": false})
}

func (p *Passkey) credential(response map[string]any) (json.RawMessage, error) {
	id := b64url.EncodeToString(p.CredentialID)
	return json.Marshal(map[string]any{"id": id, "rawId": id, "type": "public-key", "clientExtensionResults": map[string]any{}, "response": response})
}

// Assert signs a sign-in challenge. The counter rises first: the identity
// service refuses any assertion whose counter does not.
func (p *Passkey) Assert(challenge string) (json.RawMessage, error) {
	p.SignCount++
	data := p.authenticatorData(passkeyFlags)
	clientData, err := p.clientData("webauthn.get", challenge)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(append([]byte{}, data...), hash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, p.key, digest[:])
	if err != nil {
		return nil, err
	}
	return p.credential(map[string]any{
		"clientDataJSON":    b64url.EncodeToString(clientData),
		"authenticatorData": b64url.EncodeToString(data),
		"signature":         b64url.EncodeToString(signature),
		"userHandle":        b64url.EncodeToString(p.UserHandle),
	})
}

type keyFile struct {
	Version      int    `json:"version"`
	Origin       string `json:"origin"`
	CredentialID string `json:"credentialId"`
	UserHandle   string `json:"userHandle"`
	PrivateKey   string `json:"privateKey"` // base64 PKCS#8 DER
	SignCount    uint32 `json:"signCount"`
}

// Save writes the passkey atomically: a private temporary file in the same
// directory, then a rename.
func (p *Passkey) Save(path string) error {
	der, err := x509.MarshalPKCS8PrivateKey(p.key)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(keyFile{
		Version: 1, Origin: p.Origin, CredentialID: b64url.EncodeToString(p.CredentialID),
		UserHandle: b64url.EncodeToString(p.UserHandle), PrivateKey: base64.StdEncoding.EncodeToString(der), SignCount: p.SignCount,
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".passkey-*") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// LoadPasskey reads a file Save wrote. It refuses anything else.
func LoadPasskey(path string) (*Passkey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	unusable := fmt.Errorf("%s is not a passkey file this tool can use", path)
	var f keyFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&f) != nil || f.Version != 1 {
		return nil, unusable
	}
	if _, err := rpID(f.Origin); err != nil {
		return nil, unusable
	}
	id, err := b64url.DecodeString(f.CredentialID)
	if err != nil || len(id) == 0 {
		return nil, unusable
	}
	handle, err := b64url.DecodeString(f.UserHandle)
	if err != nil {
		return nil, unusable
	}
	der, err := base64.StdEncoding.DecodeString(f.PrivateKey)
	if err != nil {
		return nil, unusable
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, unusable
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.Join(unusable, errors.New("the key is not a P-256 key"))
	}
	return &Passkey{Origin: f.Origin, CredentialID: id, UserHandle: handle, SignCount: f.SignCount, key: key}, nil
}

// KeyPath is where this machine keeps the passkey for one identity service:
// $HOME/Library/Application Support/memql-owner/<relying-party id>.json.
func KeyPath(origin string) (string, error) {
	host, err := rpID(origin)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "Application Support", "memql-owner", host+".json"), nil
}
