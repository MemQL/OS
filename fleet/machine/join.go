package machine

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/MemQL/OS/fleet/machine/contract"
	"github.com/MemQL/OS/fleet/machine/host"
)

// What became of a request to be added.
const (
	Waiting     = "waiting"
	Added       = "added"
	Declined    = "declined"
	Ended       = "ended"        // over, or used, or not this machine's
	NotExpected = "not_expected" // whoever approved had not pressed "Add machine" before
	NotAllowed  = "not_allowed"  // their role may not have machines
)

var (
	validNumber  = regexp.MustCompile(`\A[0-9]{6}\z`)
	validRequest = regexp.MustCompile(`\A[A-Za-z0-9_-]{1,200}\z`)
	errName      = errors.New("the name of this machine cannot be sent")
	errTooOld    = errors.New("this instance cannot add a machine this way")
)

// Request is a machine's request to be added, which a person approves at URL,
// where they type the Number.
type Request struct {
	ID, URL, Number string
	Expires         time.Time
	// secret says that it is the same machine that fetches the key. It is sent
	// then and never before, and nobody is shown it.
	secret string
	facts  contract.Facts
	asked  time.Time // by the instance's clock
}

// Join is what became of a request. Only an added machine has the rest.
type Join struct {
	State, ID, Key string
	Name           string // what it is called there
	Company, Owner string // whose fleet it is in now
}

// Facts is what this machine says of itself under that name.
func (c *Client) Facts(name string) (contract.Facts, error) {
	h, err := c.inspect()
	if err != nil || !host.Supported(h) {
		return contract.Facts{}, errPlatform
	}
	f := contract.Facts{Name: name, Chip: h.Chip, Memory: h.MemoryGB, System: h.System, Version: Version}
	if !f.Plain() {
		return f, errName
	}
	return f, nil
}

// Ask asks the instance to add this machine, in the name of nobody yet.
func (c *Client) Ask(ctx context.Context, name string) (*Request, error) {
	facts, err := c.Facts(name)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	r := &Request{secret: base64.RawURLEncoding.EncodeToString(raw), facts: facts}
	proof := sha256.Sum256([]byte(r.secret))
	var answer struct {
		Request, URL, Number string
		Asked, Expires       time.Time
	}
	if err := c.post(ctx, "join", "", struct {
		contract.Facts
		Proof string `json:"proof"`
	}{facts, hex.EncodeToString(proof[:])}, &answer); err != nil {
		// An instance that does not know this request takes it for one that lacks its
		// key.
		if err == errProtocol || err == ErrRefused {
			err = errTooOld
		}
		return nil, err
	}
	// The address is opened in a browser and shown in a terminal.
	page, err := url.Parse(answer.URL)
	if err != nil || page.Scheme != "https" || page.Host == "" || page.User != nil || len(answer.URL) > 2000 ||
		strings.ContainsFunc(answer.URL, func(r rune) bool { return r <= ' ' || r > '~' }) ||
		answer.Asked.IsZero() || !validNumber.MatchString(answer.Number) || !validRequest.MatchString(answer.Request) {
		return nil, errProtocol
	}
	r.ID, r.URL, r.Number, r.asked, r.Expires = answer.Request, answer.URL, answer.Number, answer.Asked, answer.Expires
	return r, nil
}

// Joined asks what became of the request. The key is in one answer only.
func (c *Client) Joined(ctx context.Context, r *Request) (Join, error) {
	var j Join
	if err := c.post(ctx, "joined", "", struct {
		contract.Facts
		Request string    `json:"request"`
		Secret  string    `json:"secret"`
		Asked   time.Time `json:"asked"`
	}{r.facts, r.ID, r.secret, r.asked}, &j); err != nil {
		return Join{}, err
	}
	switch j.State {
	case Waiting, Declined, Ended, NotExpected, NotAllowed:
		return Join{State: j.State}, nil
	case Added:
		if validID.MatchString(j.ID) && validKey.MatchString(j.Key) {
			j.Name, j.Company, j.Owner = contract.PlainName(j.Name), contract.PlainName(j.Company), contract.PlainName(j.Owner)
			return j, nil
		}
	}
	return Join{}, errProtocol
}
