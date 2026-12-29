package store

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/memql"
	"github.com/MemQL/OS/discovery"
	"github.com/MemQL/OS/interface/catalogue"
	"github.com/MemQL/OS/interface/generate"
	"github.com/MemQL/OS/interface/screen"
)

const (
	limit        = 40   // generated versions a screen and shape may have
	defaultCount = 4    // versions a generate makes when count is left out
	maxCount     = 8    // the most one generate makes
	maxReason    = 1000 // characters in a vote's reason
)

// listing is the answer of every operation: the list of one screen as it now
// stands.
type listing struct {
	AccountID string       `json:"accountId"`
	Screen    string       `json:"screen"`
	Label     string       `json:"label"`
	Shape     string       `json:"shape"`
	Default   string       `json:"default"`
	Chosen    string       `json:"chosen"`
	Mine      string       `json:"mine"` // the caller's own choice, or empty
	MayManage bool         `json:"mayManage"`
	Limit     int          `json:"limit"`
	Generated int          `json:"generated"`
	Versions  []version    `json:"versions"`
	Screens   []screenName `json:"screens"`
}

type version struct {
	ID          string             `json:"id"`
	Arrangement screen.Arrangement `json:"arrangement"`
	Made        string             `json:"made"` // starter or rules
	Name        string             `json:"name"` // a starter's name
	Likes       int                `json:"likes"`
	Dislikes    int                `json:"dislikes"`
	Mine        string             `json:"mine"` // like, dislike or empty
}

type screenName struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// voteRow is a stored vote, as the list counts it.
type voteRow struct{ versionID, voterID, value string }

// state is what the store holds for one screen in one account.
type state struct {
	entry     catalogue.Entry
	shape     screen.Shape
	versions  []version // the starters, then the stored versions shown
	generated int
	votes     map[string]voteRow // by row id
	choice    map[string]any     // the stored choice, nil when there is none or it is not this screen's
	choiceErr error
	own       map[string]any // the caller's own choice as stored, nil when there is none
	ownErr    error
	mine      string // the caller's own choice, when it is of this shape
}

// do runs one operation for the caller and answers with the screen's list.
func (s *service) do(ctx context.Context, op string, args map[string]any) (listing, error) {
	account, err := fullAccount(text(args, "accountId"))
	if err != nil {
		return listing{}, err
	}
	entry, ok := s.screens(text(args, "screen"))
	if !ok {
		return listing{}, invalid("a screen of the catalogue, such as identity/sign-in")
	}
	// A list drawn from part of the rows is wrong and stated with
	// confidence, so a noted failure is returned in place of any answer.
	ctx, failures, c, err := s.enter(ctx, account)
	if err != nil {
		return listing{}, err
	}
	if (op == opGenerate || op == opSelect) && !c.mayWrite {
		return listing{}, refusedChange()
	}
	var act func(context.Context, caller, *state) error
	switch op {
	case opList:
	case opGenerate:
		n, err := countOf(args)
		if err != nil {
			return listing{}, err
		}
		act = func(ctx context.Context, c caller, st *state) error { return s.generate(ctx, c, st, n) }
	case opVote:
		v, err := voteOf(args)
		if err != nil {
			return listing{}, err
		}
		act = func(ctx context.Context, c caller, st *state) error { return s.vote(ctx, c, st, v) }
	case opSelect:
		id, err := versionIDOf(args)
		if err != nil {
			return listing{}, err
		}
		act = func(ctx context.Context, c caller, st *state) error { return s.choose(ctx, c, st, id) }
	case opOwnChoiceSet:
		id, err := versionIDOf(args)
		if err != nil {
			return listing{}, err
		}
		act = func(ctx context.Context, c caller, st *state) error { return s.chooseOwn(ctx, c, st, id) }
	case opOwnChoiceClear:
		act = s.clearOwn
	default:
		return listing{}, errors.New("interface store: unknown operation " + op)
	}
	st, err := s.load(ctx, c, entry)
	if err == nil {
		err = failures.Err()
	}
	if err != nil {
		return listing{}, err
	}
	if act != nil {
		if err := act(ctx, c, st); err != nil {
			return listing{}, err
		}
	}
	if err := failures.Err(); err != nil {
		return listing{}, err
	}
	return st.listing(c), nil
}

// load reads the screen's stored versions and votes as the caller, and its
// choice and the caller's own choice as the instance.
func (s *service) load(ctx context.Context, c caller, entry catalogue.Entry) (*state, error) {
	shape := entry.Contents.Shape()
	st := &state{entry: entry, shape: shape, votes: map[string]voteRow{}}
	for _, m := range generate.Starters(shape) {
		st.versions = append(st.versions, version{ID: m.ID, Arrangement: m.Arrangement, Made: "starter", Name: m.Origin.Choices["name"]})
	}
	stored, err := readAll(ctx, s.rows, versionsQuery, map[string]any{"accountId": c.account, "screen": shape.Screen, "shape": shape.Hash})
	if err != nil {
		return nil, err
	}
	for _, row := range stored {
		if text(row, "accountId") != c.account || text(row, "screen") != shape.Screen || text(row, "shape") != shape.Hash {
			continue
		}
		a, ok := storedArrangement(row, shape)
		if !ok || st.has(a.ID()) {
			continue
		}
		st.versions = append(st.versions, version{ID: a.ID(), Arrangement: a, Made: "rules"})
		st.generated++
	}
	counts := ctx
	if !discovery.NeedsDataRight() { // each vote is its person's own, and the instance counts them all
		if counts, err = memql.ContextAsInstance(ctx, instanceActor); err != nil {
			return nil, err
		}
	}
	votes, err := readAll(counts, s.rows, votesQuery, map[string]any{"accountId": c.account, "screen": shape.Screen})
	if err != nil {
		return nil, err
	}
	for _, row := range votes {
		if text(row, "accountId") != c.account || text(row, "screen") != shape.Screen || text(row, "id") == "" {
			continue
		}
		st.votes[text(row, "id")] = voteRow{versionID: text(row, "versionId"), voterID: text(row, "voterId"), value: text(row, "value")}
	}
	st.choice, st.choiceErr = s.readChoice(ctx, c.account, shape.Screen)
	st.own, st.ownErr = s.readOwnChoice(ctx, c, shape.Screen)
	if text(st.own, "shape") == shape.Hash {
		st.mine = text(st.own, "versionId")
	}
	return st, nil
}

// storedArrangement is a stored version's arrangement, when it parses, is in
// normal form, passes the checks for the shape and has the id its row names.
func storedArrangement(row map[string]any, shape screen.Shape) (screen.Arrangement, bool) {
	a, err := screen.ParseArrangement([]byte(text(row, "arrangement")))
	if err != nil || screen.Check(a, shape) != nil {
		return screen.Arrangement{}, false
	}
	id := text(row, "versionId")
	if a.ID() != id || screen.Normalize(a, shape).ID() != id {
		return screen.Arrangement{}, false
	}
	return a, true
}

// readChoice reads the screen's choice by its id. A row that names another
// account or screen is no choice of this one.
func (s *service) readChoice(ctx context.Context, account, name string) (map[string]any, error) {
	if s.reader == nil {
		return nil, errors.New("interface store: no reader on this node")
	}
	id := choiceRowID(account, name)
	row, found, err := s.reader.Get(ctx, choiceConcept, id)
	if err != nil || !found {
		return nil, err
	}
	if text(row.Fields, "accountId") != account || text(row.Fields, "screen") != name {
		return nil, nil
	}
	return row.Fields, nil
}

func (st *state) has(id string) bool {
	for _, v := range st.versions {
		if v.ID == id {
			return true
		}
	}
	return false
}

// listing is the state as the caller sees it.
func (st *state) listing(c caller) listing {
	l := listing{
		AccountID: c.account, Screen: st.shape.Screen, Label: st.entry.Label, Shape: st.shape.Hash,
		MayManage: c.mayWrite, Limit: limit, Generated: st.generated, Versions: []version{}, Screens: []screenName{},
	}
	for _, v := range st.versions {
		mine := voteRowID(c.account, st.shape.Screen, v.ID, c.user)
		for id, vote := range st.votes {
			if vote.versionID != v.ID {
				continue
			}
			switch vote.value {
			case "like":
				v.Likes++
			case "dislike":
				v.Dislikes++
			}
			if id == mine && vote.value != "none" {
				v.Mine = vote.value
			}
		}
		l.Versions = append(l.Versions, v)
	}
	if chosen := text(st.choice, "versionId"); chosen != "" && st.has(chosen) {
		l.Chosen = chosen
	}
	if st.mine != "" && st.has(st.mine) {
		l.Mine = st.mine
	}
	l.Default = l.Chosen
	if l.Default == "" && len(st.versions) > 0 {
		l.Default = st.versions[0].ID
	}
	for _, e := range catalogue.All() {
		l.Screens = append(l.Screens, screenName{Name: e.Contents.Screen, Label: e.Label})
	}
	return l
}

func countOf(args map[string]any) (int, error) {
	bad := invalid("a count from 1 to 8")
	var n float64
	switch v := args["count"].(type) {
	case nil:
		return defaultCount, nil
	case int:
		n = float64(v)
	case int32:
		n = float64(v)
	case int64:
		n = float64(v)
	case float64:
		n = v
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, bad
		}
		n = f
	default:
		return 0, bad
	}
	if n != math.Trunc(n) || n < 1 || n > maxCount {
		return 0, bad
	}
	return int(n), nil
}

func versionIDOf(args map[string]any) (string, error) {
	id := text(args, "versionId")
	if !versionIDForm.MatchString(id) {
		return "", invalid("a version id: 64 lower-case hex")
	}
	return id, nil
}

type ballot struct{ versionID, value, reason string }

func voteOf(args map[string]any) (ballot, error) {
	id, err := versionIDOf(args)
	if err != nil {
		return ballot{}, err
	}
	value := text(args, "value")
	if value != "like" && value != "dislike" && value != "none" {
		return ballot{}, invalid("a value of like, dislike or none")
	}
	reason, isText := args["reason"].(string)
	if args["reason"] != nil && !isText || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > maxReason {
		return ballot{}, invalid("a reason of at most 1000 characters")
	}
	return ballot{versionID: id, value: value, reason: reason}, nil
}

func (s *service) stamp() string { return s.now().UTC().Format(time.RFC3339) }

// generate makes up to n versions far from the ones the screen has and the
// ones disliked, and keeps them.
func (s *service) generate(ctx context.Context, c caller, st *state, n int) error {
	if st.generated >= limit {
		return invalid("this screen already has 40 generated versions")
	}
	n = min(n, limit-st.generated)
	have := make([]screen.Arrangement, 0, len(st.versions))
	for _, v := range st.versions {
		have = append(have, v.Arrangement)
	}
	var disliked []string
	seen := map[string]bool{}
	for _, v := range st.votes {
		if v.value == "dislike" && !seen[v.versionID] {
			seen[v.versionID] = true
			disliked = append(disliked, v.versionID)
		}
	}
	sum := sha256.Sum256([]byte("interfaceGenerate\x00" + c.account + "\x00" + st.shape.Screen + "\x00" + st.shape.Hash + "\x00" + strconv.Itoa(st.generated)))
	for _, m := range generate.More(st.shape, have, disliked, binary.BigEndian.Uint64(sum[:8]), n) {
		if err := screen.Check(m.Arrangement, st.shape); err != nil || m.Arrangement.ID() != m.ID {
			return errors.New("interface store: the rules made a version that does not pass the checks")
		}
		// Kept as the release before the pieces kept it, when it places
		// none, so that release still reads it.
		arrangement := m.Arrangement.StoredJSON()
		origin, err := json.Marshal(m.Origin)
		if err != nil {
			return err
		}
		if err := write(ctx, s.rows, saveVersion, map[string]any{
			"recordId": versionRowID(c.account, st.shape.Screen, m.ID), "accountId": c.account, "screen": st.shape.Screen,
			"shape": st.shape.Hash, "versionId": m.ID, "arrangement": string(arrangement), "origin": string(origin), "madeBy": c.user,
		}); err != nil {
			return err
		}
		st.versions = append(st.versions, version{ID: m.ID, Arrangement: m.Arrangement, Made: "rules"})
		st.generated++
	}
	return nil
}

// vote keeps the caller's vote on a version of the screen, in place of any
// vote they gave it before.
func (s *service) vote(ctx context.Context, c caller, st *state, b ballot) error {
	if !st.has(b.versionID) {
		return invalid("a version of this screen")
	}
	id := voteRowID(c.account, st.shape.Screen, b.versionID, c.user)
	// The owner field keeps its first value; send it again rather than
	// lean on the engine to keep it.
	voter := c.user
	if prior, ok := st.votes[id]; ok && prior.voterID != "" {
		voter = prior.voterID
	}
	if err := write(ctx, s.rows, saveVote, map[string]any{
		"recordId": id, "accountId": c.account, "screen": st.shape.Screen, "versionId": b.versionID,
		"voterId": voter, "value": b.value, "reason": b.reason, "votedAt": s.stamp(),
	}); err != nil {
		return err
	}
	st.votes[id] = voteRow{versionID: b.versionID, voterID: voter, value: b.value}
	return nil
}

// choose keeps the version a visitor sees. The choice keeps its first
// chooser and its latest.
func (s *service) choose(ctx context.Context, c caller, st *state, versionID string) error {
	if !st.has(versionID) {
		return invalid("a version of this screen")
	}
	if st.choiceErr != nil {
		return st.choiceErr
	}
	firstChosenBy := c.user
	if first := text(st.choice, "firstChosenBy"); first != "" {
		firstChosenBy = first
	}
	if err := write(ctx, s.rows, saveChoice, map[string]any{
		"recordId": choiceRowID(c.account, st.shape.Screen), "accountId": c.account, "screen": st.shape.Screen,
		"versionId": versionID, "firstChosenBy": firstChosenBy, "chosenBy": c.user, "chosenAt": s.stamp(),
	}); err != nil {
		return err
	}
	st.choice = map[string]any{"accountId": c.account, "screen": st.shape.Screen, "versionId": versionID, "firstChosenBy": firstChosenBy, "chosenBy": c.user}
	return nil
}
