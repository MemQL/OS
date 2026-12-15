package campaigns

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// digest.go -- how an address becomes a suppression key.
//
// The cluster-wide do-not-mail list stores a SHA-256 digest, never the
// address, so "is this address suppressed" is answerable by anyone
// holding the address and by nobody else. That only works if two
// spellings of one mailbox produce one digest, which is what
// NormalizeEmail is for.
//
// # What is normalized, and what deliberately is NOT
//
// Normalization here is CASE AND WHITESPACE ONLY:
//
//   - trim surrounding whitespace,
//   - lowercase the whole address.
//
// Lowercasing the LOCAL PART is technically over-normalization -- RFC 5321
// says the local part is case-sensitive and only the domain is not. It is
// the right call anyway, in this direction: essentially no real mail
// system treats `Alice@` and `alice@` as different people, and the two
// possible errors are not symmetric. Over-normalizing suppresses a
// message we might have been allowed to send. Under-normalizing sends a
// message to somebody who asked us not to. Only one of those is a
// compliance failure.
//
// What is NOT done, and each omission is deliberate:
//
//   - No plus-address stripping (`a+news@x` stays distinct from `a@x`).
//     Sub-addressing is how a recipient CHOOSES to separate streams, and
//     collapsing it would suppress an address the person never opted out.
//     It also is not universal -- the separator is provider-specific --
//     so a general rule would be wrong somewhere.
//   - No dot-stripping in the local part. That is a provider-specific
//     equivalence; applying it globally merges genuinely distinct
//     mailboxes on providers that do not share it.
//   - No Unicode / IDN folding. An internationalized domain has a
//     canonical A-label form, and mapping to it correctly needs IDNA
//     processing this does not do. Rather than fold half-correctly, the
//     digest is taken over the bytes as given -- a U-label and its
//     A-label spelling therefore suppress separately, which is a known
//     gap rather than a silent one.
//
// The rule to keep: any change here changes what an existing digest
// matches, so it retroactively un-suppresses rows already on the list.
// Treat this function as a stored format, not a helper.

// NormalizeEmail returns the canonical form an address is digested
// under, or "" when the input is not usable as an address at all.
func NormalizeEmail(addr string) string {
	trimmed := strings.ToLower(strings.TrimSpace(addr))
	at := strings.LastIndex(trimmed, "@")
	if at <= 0 || at == len(trimmed)-1 {
		return ""
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return ""
	}
	return trimmed
}

// EmailDigest returns the SHA-256 hex digest of the normalized address --
// the row id of its v1:campaigns:suppression entry. Returns "" for an
// address NormalizeEmail rejects, so a caller cannot accidentally
// suppress the digest of the empty string and block nothing while
// appearing to work.
func EmailDigest(addr string) string {
	normalized := NormalizeEmail(addr)
	if normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// EmailDomain returns the lowercased domain part of an address, or "" if
// there is not one. This is the only human-readable thing the suppression
// row stores: it makes "which domains are bouncing" answerable to a
// deliverability review without making "who unsubscribed" answerable to
// anyone.
func EmailDomain(addr string) string {
	normalized := NormalizeEmail(addr)
	if normalized == "" {
		return ""
	}
	return normalized[strings.LastIndex(normalized, "@")+1:]
}

// plausibleAddress reports whether a normalized address is shaped like one a
// person can be mailed at: the check NormalizeEmail leaves out, because
// NormalizeEmail is a stored format and stays minimal. One @ with something
// before it; no space, comma, semicolon, angle bracket or quote; and a domain
// with a dot that has a label on each side of it, so "a@localhost", which no
// mail from outside its own machine reaches, is refused.
//
// Shape only: no lookup of the domain and no syntax library. A stricter
// check refuses addresses that deliver, and whether an address exists is for
// its bounces to say.
func plausibleAddress(normalized string) bool {
	at := strings.LastIndex(normalized, "@")
	if at <= 0 || at == len(normalized)-1 {
		return false
	}
	local, domain := normalized[:at], normalized[at+1:]
	if strings.ContainsAny(normalized, " \t\r\n,;<>\"") || strings.Contains(local, "@") {
		return false
	}
	dot := strings.LastIndex(domain, ".")
	if dot <= 0 || dot == len(domain)-1 {
		return false
	}
	return !strings.Contains(domain, "..") && !strings.HasPrefix(domain, ".")
}
