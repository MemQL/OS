package shopper

import (
	"container/list"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBodyBytesEnv  = "MEMQL_SHOPPER_FORM_MAX_BYTES"
	formRateEnv      = "MEMQL_SHOPPER_FORM_RATE_PER_MINUTE"
	readRateEnv      = "MEMQL_SHOPPER_READ_RATE_PER_MINUTE"
	defaultMaxBytes  = int64(64 << 10)
	defaultFormRate  = 10
	defaultReadRate  = 240
	maxKeysPerBucket = 10000
)

// Limits holds the two budgets a visitor spends from: one for form posts and
// one for reads, so a page that reads a lot never uses up the visitor's posts.
// Each is keyed by site and client address, per replica: two replicas behind one
// front door each allow the configured rate. A shared counter would cost a round
// trip to the database on every public request, a worse trade for a control
// whose job is to stop a flood rather than to meter exactly.
type Limits struct {
	forms, reads *bucket
}

// NewLimits is the limits for formsPerMinute posts and readsPerMinute reads for
// each site and client address. The burst of each is one minute's rate.
func NewLimits(formsPerMinute, readsPerMinute int) *Limits {
	return &Limits{forms: newBucket(formsPerMinute), reads: newBucket(readsPerMinute)}
}

// LimitsFromEnv is the limits the environment sets:
// MEMQL_SHOPPER_FORM_RATE_PER_MINUTE (default 10) and
// MEMQL_SHOPPER_READ_RATE_PER_MINUTE (default 240). A missing, non-numeric or
// non-positive value takes the default.
func LimitsFromEnv() *Limits {
	return NewLimits(
		positiveInt(formRateEnv, defaultFormRate),
		positiveInt(readRateEnv, defaultReadRate),
	)
}

// AllowForm spends one of the form budget of client at siteID, and reports
// whether there was one to spend. A request with no address is the zero
// netip.Addr: all such requests to a site share one budget.
func (l *Limits) AllowForm(siteID string, client netip.Addr, now time.Time) bool {
	return l.forms.allow(limitKey(siteID, client), now)
}

// AllowRead is AllowForm for the read budget.
func (l *Limits) AllowRead(siteID string, client netip.Addr, now time.Time) bool {
	return l.reads.allow(limitKey(siteID, client), now)
}

func limitKey(siteID string, client netip.Addr) string {
	return siteID + "|" + client.String()
}

// maxBodyBytes is the largest form body accepted, MEMQL_SHOPPER_FORM_MAX_BYTES,
// 64 KiB by default. A zero or unparseable cap takes the default, not zero
// (which would refuse every form and say nothing about the typo) and not
// unlimited (the failure the cap exists to prevent).
func maxBodyBytes() int64 {
	raw := strings.TrimSpace(os.Getenv(maxBodyBytesEnv))
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return defaultMaxBytes
	}
	return n
}

func positiveInt(env string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(env)))
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// bucket is a token bucket per key, refilled at perMin a minute with a burst of
// perMin.
//
// A key carries a client address, so how many keys there are is the sender's to
// choose: an IPv6 block holds more addresses than any bound. The bucket holds at
// most maxSize keys, and keeps that bound one key at a time:
//
//   - A key is forgotten once its bucket has refilled. A full bucket is what an
//     unseen key gets, so holding it says nothing. Keys are kept in order of
//     last use, and before a new key is admitted every key at the least
//     recently used end whose bucket has refilled by now is dropped. A bucket
//     refills completely in one minute, so it holds only the keys that spent
//     tokens in the last minute.
//   - At the bound, a new key is refused, and every held key keeps the budget it
//     has. A flood of more addresses than the bound within one refill pays for
//     it: its next addresses wait at the door until held keys refill. Dropping
//     the whole map past the bound, or pushing the least recently used key out,
//     would hand a flood's own spent addresses a fresh burst. The price is that
//     a person whose address first arrives during such a flood is refused too,
//     on that replica, until the flood's keys refill.
type bucket struct {
	mu sync.Mutex
	// keys holds each key's entry, most recently used at the front, and entries
	// finds a key's place in it.
	keys    *list.List
	entries map[string]*list.Element
	perMin  int
	maxSize int
}

// bucketKey is one key's bucket: its tokens as of last, the instant it was last
// asked about.
type bucketKey struct {
	key    string
	tokens float64
	last   time.Time
}

func newBucket(perMinute int) *bucket {
	return &bucket{
		keys:    list.New(),
		entries: map[string]*list.Element{},
		perMin:  perMinute,
		maxSize: maxKeysPerBucket,
	}
}

// allow spends a token for key, refilling at perMin per minute with a burst
// equal to perMin.
func (b *bucket) allow(key string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	if el, held := b.entries[key]; held {
		k := el.Value.(*bucketKey)
		tokens := b.tokensAt(k, now)
		k.last = now
		b.keys.MoveToFront(el)
		if tokens < 1 {
			k.tokens = tokens
			return false
		}
		k.tokens = tokens - 1
		return true
	}
	b.forgetRefilled(now)
	if len(b.entries) >= b.maxSize {
		return false
	}
	b.entries[key] = b.keys.PushFront(&bucketKey{key: key, tokens: float64(b.perMin) - 1, last: now})
	return true
}

// tokensAt is what k's bucket holds at now: its tokens refilled at perMin a
// minute since it was last asked about, never past the burst.
func (b *bucket) tokensAt(k *bucketKey, now time.Time) float64 {
	burst := float64(b.perMin)
	return min(burst, k.tokens+now.Sub(k.last).Minutes()*burst)
}

// forgetRefilled drops, from the least recently used end, every key whose
// bucket has refilled by now, and stops at the first that has not. A key that
// has refilled further in is dropped once the keys used before it have refilled
// too, at most a minute on.
func (b *bucket) forgetRefilled(now time.Time) {
	for el := b.keys.Back(); el != nil; el = b.keys.Back() {
		k := el.Value.(*bucketKey)
		if b.tokensAt(k, now) < float64(b.perMin) {
			return
		}
		b.keys.Remove(el)
		delete(b.entries, k.key)
	}
}

// size is how many keys the bucket holds.
func (b *bucket) size() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.entries)
}
