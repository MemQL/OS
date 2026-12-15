package campaigns

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// token.go -- the unsubscribe capability.
//
// # Why a sealed token and not a stored one
//
// Every other credential on the platform is a random secret whose SHA-256
// hash is stored on a row (magic links, PATs, enrolment tokens). This one
// is not, and the reason is volume: a stored token means one row per
// (recipient, campaign) MINTED AT SEND TIME, which doubles the write load
// of a send and leaves a table that grows without bound and can never be
// pruned, because an unsubscribe link in somebody's inbox has to keep
// working years later.
//
// Authenticated encryption gives the same unforgeability with no storage.
// The token carries, sealed, the identities and mailbox digest the endpoint
// needs; the endpoint opens it and refuses anything that does not open.
// There is nothing to look up, nothing to expire, and nothing to grow.
//
// # What the token is allowed to do, and why that is safe to hand out
//
// Exactly one thing: suppress the original mailbox digest for its sealed
// organization. It is not a session, grants no read, and contains no
// address. The recipient row only supplies optional display and audit
// metadata. So the worst a leaked token does is unsubscribe the person it
// was already going to let unsubscribe.
//
// It is deliberately NOT expiring. An unsubscribe link that has gone
// stale is a compliance failure dressed as hygiene: the recipient clicks,
// nothing happens, and the next campaign arrives anyway.
//
// # Why it is sealed and not only signed
//
// The source's format, u3, was signed and readable: the owner, the
// recipient, the organization and the mailbox digest rode in base64 beside
// their tag. The digest is an unkeyed SHA-256 of the address, so whoever
// holds it can confirm a guessed address offline, and the token travels in
// every footer link, every List-Unsubscribe header and every one-click POST:
// into access logs this code does not control, and into browser history.
// u4 seals the same fields the way link_token.go seals a page link:
//
//	u4.<keyId>.<base64url(nonce || ciphertext || tag)>
//
// The payload is JSON under the one-letter names LinkPayload uses, sealed
// with AES-256-GCM under a key derived from the link key with HKDF-SHA256
// (info "memql/email/unsubscribe/v1", not the page links'
// "memql/email/link/v1", so neither family's key opens the other's tokens),
// under a fresh 96-bit random nonce per token, with the header "u4.<keyId>"
// as associated data, so neither the version nor the key id can be edited.
// What link_token.go says about the nonce limit applies here unchanged. The
// key id stays in the clear: it only names which key to try.
//
// # Why the owner id is in the token
//
// The endpoint has to read an OWNED row (the recipient) to learn the
// address, and owned-tier reads inject `ownerUserId==actor.userId`. An
// unauthenticated HTTP request has no actor, so the endpoint must
// impersonate one -- and the only safe source for WHICH one is a value
// the server itself sealed. Taking it from a query parameter would let a
// caller aim the impersonation; taking it from the token means it can
// only ever name the owner that minted the link.
//
// # Rotating the secret
//
// The token names the KEY it was sealed with, and the verifier holds a
// ring of two (linkKeys.ring): the instance secrets EMAIL_LINK_KEY and the
// optional EMAIL_LINK_KEY_PREVIOUS. Minting only ever uses the first;
// verification uses whichever the key id names. So a rotation is "copy
// current to previous, set current to a new key" (os-deploy email-link-key
// --rotate) and every link already in a mailbox keeps working.
//
// The key id is DERIVED FROM THE SECRET (a truncated HMAC of a fixed
// label under it), not a position or a counter. That is the load-bearing
// choice: a token minted today is verified by a node on which that same
// secret has since become the PREVIOUS one, so a positional label
// ("current" / "previous") would be wrong exactly when it is needed, and
// a counter would be one more value an operator can set inconsistently
// across replicas. A digest of the key is true wherever the key is.
//
// It discloses nothing an attacker does not already hold: anyone with a
// token can already test a guessed secret against its 128-bit GCM tag,
// which is a strictly better test than 32 bits of a fixed-label digest.
//
// HOW LONG AN OLD LINK KEEPS WORKING: forever, until a SECOND rotation.
// The first os-deploy email-link-key --rotate after a link was sealed
// keeps its key as the previous one; the second drops it. The window is
// counted in rotations, not days -- there is no time-based expiry
// anywhere in this file, deliberately (see above).

const (
	// unsubscribeTokenVersion prefixes every token so a future format
	// change is distinguishable from a corrupt one -- the failure a
	// version-less token format produces is "invalid link", which tells
	// a recipient nothing and an operator less.
	//
	// u4 seals what u3 signed. No earlier format is accepted: u1 carries no
	// key id, so a verifier could only try every key it holds and hope; u2
	// binds neither organization nor mailbox; u3 carries the mailbox digest
	// readable. No link in any of them was ever signed with this instance's
	// link key, so none could verify here.
	unsubscribeTokenVersion = "u4"

	// unsubscribeTokenParts is the part count of a well-formed token:
	// version, key id, sealed payload.
	unsubscribeTokenParts = 3

	// unsubscribeKeyIDBytes is how much of the key-id digest rides in the
	// token. 4 bytes is a label, not a secret: its only job is to pick
	// one of at most two keys, and a collision between the two costs a
	// second attempt to open rather than an admission (the verifier tries
	// every key whose id matches).
	unsubscribeKeyIDBytes = 4

	// unsubscribeKeyIDLabel domain-separates the key-id digest from every
	// other use of the secret. It is u3's label, so UnsubscribeKeyID names a
	// secret as it did, and it is not the page links' label, so one secret
	// names itself differently in each family.
	unsubscribeKeyIDLabel = "memql/campaigns/unsubscribe/key-id"

	// unsubscribeSealInfo is the HKDF info the sealing key is derived under.
	// It is not linkSealInfo, so one link key gives each family a key of its
	// own.
	unsubscribeSealInfo = "memql/email/unsubscribe/v1"

	// unsubscribeSealKeyBytes makes the cipher AES-256.
	unsubscribeSealKeyBytes = 32

	// unsubscribeMinSealedBytes is the least a sealed segment can be: the
	// 12-byte nonce and the 16-byte tag of AES-GCM around an empty payload.
	unsubscribeMinSealedBytes = 12 + 16

	// maxUnsubscribeTokenBytes is the longest token either side will handle.
	maxUnsubscribeTokenBytes = 4096
)

var (
	errBadToken = errors.New("campaigns: unsubscribe token is not valid")

	// errUnknownUnsubscribeKey is the ONE failure an operator can fix,
	// and the only reason it is distinguishable from errBadToken: it
	// means a rotation dropped a secret that had already sealed live
	// links. The recipient still gets the same "not valid" page -- the
	// distinction exists for the log line, not for the wire.
	errUnknownUnsubscribeKey = errors.New("campaigns: unsubscribe token names a signing key this node does not hold")
)

// UnsubscribeKeyID is the short public id of a signing secret: the first
// bytes of HMAC-SHA256(secret, label), hex-encoded. Stable for a given
// secret and independent of which slot the secret currently occupies.
func UnsubscribeKeyID(secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(unsubscribeKeyIDLabel))
	return hex.EncodeToString(mac.Sum(nil)[:unsubscribeKeyIDBytes])
}

// wellFormedKeyID reports whether segment has the one shape a key id of n
// bytes has as UnsubscribeKeyID and LinkKeyID write it: 2n lowercase hex
// characters. Both parsers refuse any other shape before they look at a key,
// so a key id that no key could have is a bad token, never an unknown key.
func wellFormedKeyID(segment string, n int) bool {
	if len(segment) != 2*n {
		return false
	}
	for i := 0; i < len(segment); i++ {
		if c := segment[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// UnsubscribePayload binds a sent message to its organization and mailbox
// digest. Moving or deleting a recipient later cannot redirect that opt-out.
// CampaignID keeps its place in the format, though nothing here sets it yet.
// It is sealed as JSON under the names LinkPayload uses for the same fields.
type UnsubscribePayload struct {
	OwnerUserID string `json:"o"`
	RecipientID string `json:"r"`
	CampaignID  string `json:"c,omitempty"`
	AccountID   string `json:"a,omitempty"`
	EmailDigest string `json:"d,omitempty"`
}

// MintUnsubscribeToken seals payload under secret, the current link key:
// u4.<keyId>.<base64url(nonce || ciphertext || tag)>. The organization is
// sealed in its bare form; the caller's payload is unchanged.
func MintUnsubscribeToken(secret string, payload UnsubscribePayload) (string, error) {
	return mintUnsubscribeToken(rand.Reader, secret, payload)
}

// mintUnsubscribeToken is MintUnsubscribeToken with its source of
// randomness named, as mintLinkToken is, so a test can seal under a nonce it
// chose. It reads exactly one nonce and refuses to seal without one.
func mintUnsubscribeToken(random io.Reader, secret string, payload UnsubscribePayload) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", errors.New("campaigns: no email link key is held, so no unsubscribe link can be sealed")
	}
	payload.AccountID = bare(payload.AccountID)
	if err := validateUnsubscribePayload(payload); err != nil {
		return "", err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("campaigns: cannot encode the unsubscribe link: %w", err)
	}
	aead, err := unsubscribeSealer(secret)
	if err != nil {
		return "", fmt.Errorf("campaigns: cannot seal the unsubscribe link: %w", err)
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(random, nonce); err != nil {
		return "", fmt.Errorf("campaigns: cannot seal the unsubscribe link, no nonce: %w", err)
	}
	header := unsubscribeTokenVersion + "." + UnsubscribeKeyID(secret)
	sealed := aead.Seal(nonce, nonce, raw, []byte(header))
	token := header + "." + base64.RawURLEncoding.EncodeToString(sealed)
	if len(token) > maxUnsubscribeTokenBytes {
		return "", fmt.Errorf("campaigns: the unsubscribe link would be %d bytes, over the %d byte limit", len(token), maxUnsubscribeTokenBytes)
	}
	return token, nil
}

// unsubscribeSealer is the AEAD one secret seals and opens unsubscribe
// tokens with: AES-256-GCM under a key derived from the secret with
// HKDF-SHA256 under unsubscribeSealInfo, so it is neither the page links'
// key nor the secret itself, which keys the key id's HMAC.
func unsubscribeSealer(secret string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(secret), nil, unsubscribeSealInfo, unsubscribeSealKeyBytes)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// ParseUnsubscribeToken opens a u4 token against the key ring and returns
// what it carries.
//
// keys is linkKeys.ring(): the current key, then the previous one. Blank
// entries are ignored, and a ring with nothing else in it refuses every
// token. What costs no key is checked first -- the size, the parts and the
// version, the shape of the key id, the one spelling of the sealed segment
// and its length -- so a string that is not a token is a bad token, never an
// unknown key, and costs no key derivation. Then the key the token names
// opens it, and what it opens to is held to the rules minting applies.
//
// On any error the payload is the zero value.
func ParseUnsubscribeToken(keys []string, token string) (UnsubscribePayload, error) {
	empty := UnsubscribePayload{}
	// A blank key is not a key. An empty secret derives a key like any
	// other, so a token sealed under it would open; linkKeys.ring never
	// yields one, and this keeps a caller that builds its own ring from
	// opening that hole.
	ring := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.TrimSpace(key) != "" {
			ring = append(ring, key)
		}
	}
	if len(ring) == 0 {
		return empty, errors.New("campaigns: no email link key is held, so no unsubscribe link can be opened")
	}
	if len(token) > maxUnsubscribeTokenBytes {
		return empty, errBadToken
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != unsubscribeTokenParts || parts[0] != unsubscribeTokenVersion {
		return empty, errBadToken
	}
	if !wellFormedKeyID(parts[1], unsubscribeKeyIDBytes) {
		return empty, errBadToken
	}
	// Go's decoder ignores CR and LF anywhere in its input and does not
	// require the unused bits of the last character to be zero, so several
	// spellings decode to the bytes that open. Re-encoding and comparing
	// leaves exactly one.
	sealed, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || base64.RawURLEncoding.EncodeToString(sealed) != parts[2] {
		return empty, errBadToken
	}
	if len(sealed) < unsubscribeMinSealedBytes {
		return empty, errBadToken
	}

	// Narrow to the key the token names: "a rotation dropped a key" is then
	// told apart from "somebody is guessing", and a probe costs no attempt
	// to open under every key held.
	header := parts[0] + "." + parts[1]
	var raw []byte
	named, opened := false, false
	for _, key := range ring {
		if !hmac.Equal([]byte(UnsubscribeKeyID(key)), []byte(parts[1])) {
			continue
		}
		named = true
		aead, err := unsubscribeSealer(key)
		if err != nil {
			continue
		}
		nonce, ciphertext := sealed[:aead.NonceSize()], sealed[aead.NonceSize():]
		if plaintext, err := aead.Open(nil, nonce, ciphertext, []byte(header)); err == nil {
			raw, opened = plaintext, true
			break
		}
	}
	if !named {
		return empty, errUnknownUnsubscribeKey
	}
	if !opened {
		return empty, errBadToken
	}

	var payload UnsubscribePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return empty, errBadToken
	}
	if validateUnsubscribePayload(payload) != nil {
		return empty, errBadToken
	}
	return payload, nil
}

// validateUnsubscribePayload is what a token must carry, checked when
// minting and again when parsing, so that no link goes out that its own
// parser would refuse: an owner and a recipient, a mailbox digest with any
// organization, and a digest, where there is one, as 64 lowercase hex
// characters.
func validateUnsubscribePayload(p UnsubscribePayload) error {
	if p.OwnerUserID == "" || p.RecipientID == "" {
		return errors.New("campaigns: unsubscribe token needs both an owner and a recipient")
	}
	if p.AccountID != "" && !validEmailDigest(p.EmailDigest) {
		return errors.New("campaigns: organization unsubscribe token requires a mailbox digest")
	}
	if p.EmailDigest != "" && !validEmailDigest(p.EmailDigest) {
		return errors.New("campaigns: unsubscribe token needs the mailbox digest as 64 lowercase hex characters")
	}
	return nil
}

func validEmailDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && value == strings.ToLower(value)
}

// ring is the verification ring, in preference order: the current key
// first (the common case matches on the first try), then the previous one
// if a rotation is in effect.
//
// Deduplicated, because "previous == current" is a rotation somebody
// started and did not finish, and it should cost one comparison rather
// than two. Blank entries are dropped: a blank key is one the node does not
// have, and an empty secret derives a sealing key like any other, so it
// would open a token sealed by anybody who noticed.
func (k linkKeys) ring() []string {
	keys := make([]string, 0, 2)
	for _, candidate := range []string{k.Current, k.Previous} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		duplicate := false
		for _, held := range keys {
			if held == candidate {
				duplicate = true
			}
		}
		if !duplicate {
			keys = append(keys, candidate)
		}
	}
	return keys
}
