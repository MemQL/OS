package branding

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/MemQL/Engine/app"
	"github.com/MemQL/Engine/component/memql"

	builtin "github.com/MemQL/OS/branding/kits"
)

const otherAccount = "v1:accounts:account:other"

type answerMark struct {
	MediaType string `json:"mediaType"`
	Data      []byte `json:"data"`
}

type answerKit struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Label     string       `json:"label"`
	Light     builtin.Mode `json:"light"`
	Dark      builtin.Mode `json:"dark"`
	Mark      *answerMark  `json:"mark"`
	MarkLight *answerMark  `json:"markLight"`
	MarkDark  *answerMark  `json:"markDark"`
}

// brandOf asks for the account's kits and reads the answer strictly. Every
// answer is never empty, and every kit in it passes Branding's palette rule.
func brandOf(t *testing.T, s *service, account string) []answerKit {
	t.Helper()
	doc, err := s.PublicBrand(context.Background(), account)
	if err != nil {
		t.Fatalf("PublicBrand(%s): %v", account, err)
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	var got struct {
		Kits []answerKit `json:"kits"`
	}
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("%v: %s", err, doc)
	}
	if len(got.Kits) == 0 || len(got.Kits) > 12 {
		t.Fatalf("%d kits: %s", len(got.Kits), doc)
	}
	for _, k := range got.Kits {
		if k.ID == "" || k.Name == "" || k.Label == "" {
			t.Errorf("a kit without its id, name or label: %+v", k)
		}
		if err := validateModes(modeMap(k.Light), modeMap(k.Dark)); err != nil {
			t.Errorf("%s fails the palette rule: %v", k.ID, err)
		}
	}
	return got.Kits
}

func idsOf(list []answerKit) []string {
	var out []string
	for _, k := range list {
		out = append(out, k.ID)
	}
	return out
}

// catalogOf is a second account's catalog over the same rows and files.
func catalogOf(t *testing.T, account string, rows *memoryRows, files *memoryFiles) *catalog {
	t.Helper()
	c := &catalog{ctx: t.Context(), rows: rows, files: files, hold: &testGate{}, starter: starterKit(account, "Example")}
	if err := c.loadDefault(); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *catalog) archive(t *testing.T, k kit) {
	t.Helper()
	if _, err := c.remove(map[string]any{"accountId": c.starter.AccountID, "kitId": k.ID, "expectedRevision": k.Revision}); err != nil {
		t.Fatal(err)
	}
}

// spoil makes a stored kit's row fail Branding's own checks.
func spoil(rows *memoryRows, id string) {
	row := maps.Clone(rows.rows[kitConcept][id])
	light := maps.Clone(row["light"].(map[string]any))
	light["accent"] = "blue"
	row["light"] = light
	rows.put(kitConcept, id, row)
}

func checkBuiltins(t *testing.T, got []answerKit) {
	t.Helper()
	want := builtin.Builtin()
	if len(got) != 8 || got[0].ID != "evergreen" {
		t.Fatalf("expected the eight built-in kits, Evergreen first: %v", idsOf(got))
	}
	for i, k := range got {
		w := want[i]
		if k.ID != w.ID || k.Name != w.Name || k.Label != w.Label || !reflect.DeepEqual(k.Light, w.Light) || !reflect.DeepEqual(k.Dark, w.Dark) {
			t.Errorf("%s is not as built in: %+v", w.ID, k)
		}
		for _, m := range []builtin.Mode{k.Light, k.Dark} {
			if m.AccentText == "" || len(m.Series) != 3 {
				t.Errorf("%s lacks its accent ink or three series colours: %+v", k.ID, m)
			}
		}
		if k.Mark != nil || k.MarkLight == nil || k.MarkDark == nil {
			t.Fatalf("%s: expected a mark for light and one for dark", k.ID)
		}
		if k.MarkLight.MediaType != "image/svg+xml" || !bytes.Equal(k.MarkLight.Data, w.MarkLight) ||
			k.MarkDark.MediaType != "image/svg+xml" || !bytes.Equal(k.MarkDark.Data, w.MarkDark) {
			t.Errorf("%s: the marks are not the built-in SVG", k.ID)
		}
	}
}

func TestPublicBrandOfAnAccountWithADefault(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	harbor := c.newKit(t, "Harbor")
	c.choose(t, harbor)
	beacon := c.offer(t, "Beacon", true)
	c.offer(t, "Cove", false)
	c.archive(t, c.offer(t, "Delta", true))
	got := brandOf(t, publicService(rows, files), testAccount)
	if want := []string{harbor.ID, beacon.ID}; !reflect.DeepEqual(idsOf(got), want) {
		t.Fatalf("got %v, want %v", idsOf(got), want)
	}
	// The brand's name is the default's; each kit's label is its own name.
	if got[0].Name != "Harbor" || got[0].Label != "Harbor" || got[1].Name != "Harbor" || got[1].Label != "Beacon" {
		t.Fatalf("names and labels: %+v", got)
	}
}

func TestPublicBrandKeepsTheDefaultFirstAndOrdersTheRestByNameThenID(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	zed := c.newKit(t, "Zed")
	c.choose(t, zed)
	zeta := c.offer(t, "Zeta", true)
	lower, upper := c.offer(t, "beacon", true), c.offer(t, "Beacon", true)
	a1, a2 := c.offer(t, "Alpha", true), c.offer(t, "Alpha", true)
	if a2.ID < a1.ID {
		a1, a2 = a2, a1
	}
	// By name without regard to case, then by name, then by id.
	got := brandOf(t, publicService(rows, files), testAccount)
	if want := []string{zed.ID, a1.ID, a2.ID, upper.ID, lower.ID, zeta.ID}; !reflect.DeepEqual(idsOf(got), want) {
		t.Fatalf("got %v, want %v", idsOf(got), want)
	}
}

// store writes a copy of k as a new kit of its account straight into the
// rows, under name, past the operations and their limit, as a stored state
// they no longer allow or a large account would hold.
func store(t *testing.T, rows *memoryRows, k kit, name, status string, offered bool) kit {
	t.Helper()
	k.ID = kitConcept + ":" + fmt.Sprintf("stored-%s-%s-%t", name, status, offered)
	k.Name, k.Status, k.Offered = name, status, offered
	rows.put(kitConcept, k.ID, k.fields())
	return k
}

func TestPublicBrandHoldsAtMostTwelveKits(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	zed := c.newKit(t, "Zed")
	c.choose(t, zed)
	want := []string{zed.ID}
	for i := range 14 {
		k := store(t, rows, zed, fmt.Sprintf("Kit %02d", i), "active", true)
		if i < 11 {
			want = append(want, k.ID)
		}
	}
	got := brandOf(t, publicService(rows, files), testAccount)
	if !reflect.DeepEqual(idsOf(got), want) {
		t.Fatalf("got %v, want %v", idsOf(got), want)
	}
}

func TestPublicBrandKeepsToItsAccount(t *testing.T) {
	mine, rows, files := newTestCatalog(t, testAccount)
	harbor := mine.newKit(t, "Harbor")
	mine.choose(t, harbor)
	theirs := catalogOf(t, otherAccount, rows, files)
	cove := theirs.newKit(t, "Cove")
	theirs.choose(t, cove)
	theirs.offer(t, "Beacon", true)
	if got := brandOf(t, publicService(rows, files), testAccount); !reflect.DeepEqual(idsOf(got), []string{harbor.ID}) {
		t.Fatalf("another account's offered kit is offered here: %v", idsOf(got))
	}
}

func TestPublicBrandFallsBackToThePrimaryAccount(t *testing.T) {
	primary, rows, files := newTestCatalog(t, testAccount)
	harbor := primary.newKit(t, "Harbor")
	primary.choose(t, harbor)
	beacon := primary.offer(t, "Beacon", true)
	theirs := catalogOf(t, otherAccount, rows, files)
	theirs.offer(t, "Cove", true) // offered, but the account has chosen no default
	s := publicService(rows, files)
	want := []string{harbor.ID, beacon.ID}
	if got := brandOf(t, s, otherAccount); !reflect.DeepEqual(idsOf(got), want) {
		t.Fatalf("got %v, want the primary account's %v", idsOf(got), want)
	}
	// A default that cannot be shown is no default.
	rows.put(defaultConcept, defaultID(otherAccount), map[string]any{"accountId": otherAccount, "kitId": kitConcept + ":gone"})
	if got := brandOf(t, s, otherAccount); !reflect.DeepEqual(idsOf(got), want) {
		t.Fatalf("got %v, want the primary account's %v", idsOf(got), want)
	}
}

func TestPublicBrandWithNoDefaultAnywhere(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.offer(t, "Harbor", true)
	catalogOf(t, otherAccount, rows, files).offer(t, "Cove", true)
	s := publicService(rows, files)
	checkBuiltins(t, brandOf(t, s, testAccount))
	checkBuiltins(t, brandOf(t, s, otherAccount))
}

func TestPublicBrandWithoutAReader(t *testing.T) {
	checkBuiltins(t, brandOf(t, &service{}, testAccount))
}

// findFails reads one row as the reader does, but cannot find rows by field.
type findFails struct {
	rowsReader
	err error
}

func (r findFails) Find(context.Context, string, string, string) ([]app.Row, error) {
	return nil, r.err
}

func TestPublicBrandWhenAReadFails(t *testing.T) {
	failure := errors.New("storage unavailable")
	s := &service{reader: rowsReader{rows: newMemoryRows(), err: failure}}
	if doc, err := s.PublicBrand(context.Background(), testAccount); !errors.Is(err, failure) || doc != nil {
		t.Fatalf("got %s, %v", doc, err)
	}
	c, rows, files := newTestCatalog(t, testAccount)
	c.choose(t, c.newKit(t, "Harbor"))
	s = publicService(rows, files)
	s.reader = findFails{rowsReader{rows: rows}, failure}
	if doc, err := s.PublicBrand(context.Background(), testAccount); !errors.Is(err, failure) || doc != nil {
		t.Fatalf("got %s, %v", doc, err)
	}
}

func TestPublicBrandRefusesAMalformedAccount(t *testing.T) {
	for _, s := range []*service{publicService(newMemoryRows(), newMemoryFiles()), {}} {
		for _, bad := range []string{"", "self ", "v1:deployables:site:self", testAccount + ":other"} {
			if doc, err := s.PublicBrand(context.Background(), bad); !errors.Is(err, memql.ErrInvalidArgument) || doc != nil {
				t.Errorf("%q: %s, %v", bad, doc, err)
			}
		}
	}
}

func TestPublicBrandLeavesOutAKitThatCannotBeDecoded(t *testing.T) {
	primary, rows, files := newTestCatalog(t, testAccount)
	harbor := primary.newKit(t, "Harbor")
	primary.choose(t, harbor)
	beacon := primary.offer(t, "Beacon", true)
	theirs := catalogOf(t, otherAccount, rows, files)
	cove := theirs.newKit(t, "Cove")
	theirs.choose(t, cove)
	spoiled := theirs.offer(t, "Delta", true)
	spoil(rows, spoiled.ID)
	s := publicService(rows, files)
	if got := brandOf(t, s, otherAccount); !reflect.DeepEqual(idsOf(got), []string{cove.ID}) {
		t.Fatalf("got %v, want only %s", idsOf(got), cove.ID)
	}
	// A default that cannot be decoded empties rule 1: the primary account's
	// list follows, and with that spoiled too, the built-in kits.
	spoil(rows, cove.ID)
	if got := brandOf(t, s, otherAccount); !reflect.DeepEqual(idsOf(got), []string{harbor.ID, beacon.ID}) {
		t.Fatalf("got %v, want the primary account's", idsOf(got))
	}
	spoil(rows, harbor.ID)
	checkBuiltins(t, brandOf(t, s, otherAccount))
	checkBuiltins(t, brandOf(t, s, testAccount))
	// A default row naming a malformed kit id is no default either.
	rows.put(defaultConcept, defaultID(testAccount), map[string]any{"accountId": testAccount, "kitId": "v1:branding:brandKit:a:b"})
	checkBuiltins(t, brandOf(t, s, testAccount))
}

func TestPublicBrandOfAStoredKit(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	svg := func(body string) []byte { return svgDoc("0 0 64 64", body) }
	symbol, icon := svg(`<path d="M0 0h1v1z"/>`), svg(`<path d="M0 0h2v2z"/>`)
	large := largeSVG(t, 70000)
	k := c.newKit(t, "Harbor")
	k = c.give(t, k, "symbol", "any", symbol)
	k = c.give(t, k, "symbol", "light", large) // over the limit: not sent
	k = c.give(t, k, "icon", "light", icon)
	k = c.give(t, k, "logo", "dark", large) // over the limit: not sent
	c.choose(t, k)
	got := brandOf(t, publicService(rows, files), testAccount)
	if len(got) != 1 {
		t.Fatalf("got %v", idsOf(got))
	}
	g := got[0]
	if g.ID != k.ID || g.Name != "Harbor" || g.Label != "Harbor" {
		t.Fatalf("id, name, label: %+v", g)
	}
	if !reflect.DeepEqual(modeMap(g.Light), harborLight) || !reflect.DeepEqual(modeMap(g.Dark), harborDark) {
		t.Fatalf("the colours are not as stored: %+v", g)
	}
	for _, m := range []builtin.Mode{g.Light, g.Dark} {
		if m.AccentText != "" || m.Series != nil {
			t.Fatalf("a stored kit suggests no colours: %+v", m)
		}
	}
	if g.Mark == nil || g.Mark.MediaType != "image/svg+xml" || !bytes.Equal(g.Mark.Data, symbol) {
		t.Errorf("mark: %+v", g.Mark)
	}
	if g.MarkLight == nil || !bytes.Equal(g.MarkLight.Data, icon) {
		t.Errorf("markLight: %+v", g.MarkLight)
	}
	if g.MarkDark != nil {
		t.Errorf("markDark over the limit was sent")
	}
}

func TestPublicBrandOfAStoredKitWithoutMarks(t *testing.T) {
	c, rows, _ := newTestCatalog(t, testAccount)
	c.choose(t, c.give(t, c.newKit(t, "Harbor"), "symbol", "any", svgDoc("0 0 64 64", `<path d="M0 0h1v1z"/>`)))
	got := brandOf(t, publicService(rows, nil), testAccount)
	if got[0].Mark != nil || got[0].MarkLight != nil || got[0].MarkDark != nil {
		t.Fatalf("a mark with no file store: %+v", got[0])
	}
	doc, _ := publicService(rows, nil).PublicBrand(context.Background(), testAccount)
	for _, key := range []string{`"accentText"`, `"series"`, `"mark"`, `"markLight"`, `"markDark"`} {
		if bytes.Contains(doc, []byte(key)) {
			t.Errorf("%s is sent empty: %s", key, doc)
		}
	}
}

func TestPublicBrandAnswersAreSortedStable(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.choose(t, c.newKit(t, "Harbor"))
	for _, name := range []string{"Cove", "Beacon", "Delta"} {
		c.offer(t, name, true)
	}
	s := publicService(rows, files)
	first, _ := s.PublicBrand(context.Background(), testAccount)
	for range 5 {
		if again, _ := s.PublicBrand(context.Background(), testAccount); !bytes.Equal(again, first) {
			t.Fatal("the answer changed between reads")
		}
	}
	labels := []string{}
	for _, k := range brandOf(t, s, testAccount) {
		labels = append(labels, k.Label)
	}
	if !slices.Equal(labels, []string{"Harbor", "Beacon", "Cove", "Delta"}) {
		t.Fatalf("labels %v", labels)
	}
}

// cappedReader cuts every Find at 50 rows, in no order, as the Engine's
// default window does.
type cappedReader struct{ rowsReader }

func (r cappedReader) Find(ctx context.Context, concept, field, value string) ([]app.Row, error) {
	found, err := r.rowsReader.Find(ctx, concept, field, value)
	if len(found) > 50 {
		found = found[:50]
	}
	return found, err
}

func TestPublicBrandOfAnAccountWithManyKits(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	harbor := c.newKit(t, "Harbor")
	c.choose(t, harbor)
	want := []string{harbor.ID}
	for _, name := range []string{"Anchor", "beacon", "Cove"} {
		want = append(want, store(t, rows, harbor, name, "active", true).ID)
	}
	for i := range 40 {
		store(t, rows, harbor, fmt.Sprintf("Archived %02d", i), "archived", true)
	}
	for i := range 16 {
		store(t, rows, harbor, fmt.Sprintf("Plain %02d", i), "active", false)
	}
	if n := len(rows.rows[kitConcept]); n != 60 {
		t.Fatalf("%d kits", n)
	}
	s := publicService(rows, files)
	s.reader = cappedReader{rowsReader{rows: rows}}
	for range 5 {
		if got := brandOf(t, s, testAccount); !reflect.DeepEqual(idsOf(got), want) {
			t.Fatalf("got %v, want %v", idsOf(got), want)
		}
	}
}

func TestPublicBrandDropsAKitArchivedOrUnmarked(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	harbor := c.newKit(t, "Harbor")
	c.choose(t, harbor)
	beacon, cove := c.offer(t, "Beacon", true), c.offer(t, "Cove", true)
	s := publicService(rows, files)
	if got := brandOf(t, s, testAccount); !reflect.DeepEqual(idsOf(got), []string{harbor.ID, beacon.ID, cove.ID}) {
		t.Fatalf("got %v", idsOf(got))
	}
	c.archive(t, beacon)
	c.setOffered(t, cove, false)
	if got := brandOf(t, s, testAccount); !reflect.DeepEqual(idsOf(got), []string{harbor.ID}) {
		t.Fatalf("an archived or unmarked kit is still offered: %v", idsOf(got))
	}
}

func TestAKitStoredBeforeItCouldBeOfferedIsNot(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	harbor := c.newKit(t, "Harbor")
	c.choose(t, harbor)
	old := store(t, rows, harbor, "Old", "active", false)
	row := rows.rows[kitConcept][old.ID]
	delete(row, "offered")
	delete(row, "offeredTo")
	got, err := c.read(old.ID)
	if err != nil || got.Offered {
		t.Fatalf("an old kit reads as offered %v (%v)", got.Offered, err)
	}
	if ids := idsOf(brandOf(t, publicService(rows, files), testAccount)); !reflect.DeepEqual(ids, []string{harbor.ID}) {
		t.Fatalf("got %v", ids)
	}
}

// failingGet fails the read of one row by id.
type failingGet struct {
	rowsReader
	concept, id string
	err         error
}

func (r failingGet) Get(ctx context.Context, concept, id string) (app.Row, bool, error) {
	if concept == r.concept && (r.id == "" || id == r.id) {
		return app.Row{}, false, r.err
	}
	return r.rowsReader.Get(ctx, concept, id)
}

func TestPublicBrandWhenAKitOrThePrimaryAccountCannotBeRead(t *testing.T) {
	failure := errors.New("storage unavailable")
	c, rows, files := newTestCatalog(t, testAccount)
	c.choose(t, c.newKit(t, "Harbor"))
	s := publicService(rows, files)
	s.reader = failingGet{rowsReader{rows: rows}, kitConcept, "", failure}
	if doc, err := s.PublicBrand(context.Background(), testAccount); !errors.Is(err, failure) || doc != nil {
		t.Fatalf("the kit's read failed: %s, %v", doc, err)
	}
	s.reader = failingGet{rowsReader{rows: rows}, defaultConcept, defaultID(testAccount), failure}
	if doc, err := s.PublicBrand(context.Background(), otherAccount); !errors.Is(err, failure) || doc != nil {
		t.Fatalf("the primary account's read failed: %s, %v", doc, err)
	}
}

// companyBrandIs asks what the account's company chose, and holds the answer
// to the kits of these ids and, where there are any, to what PublicBrand says.
// With no ids, no account may have chosen one that PublicBrand would answer.
func companyBrandIs(t *testing.T, s *service, account string, ids ...string) {
	t.Helper()
	doc, err := s.CompanyBrand(context.Background(), account)
	if err != nil {
		t.Fatalf("CompanyBrand(%s): %v", account, err)
	}
	if len(ids) == 0 {
		if string(doc) != `{"kits":[]}` {
			t.Fatalf("with nothing chosen for %s: %.200s", account, doc)
		}
		// Anyone may still see the account in a built-in kit.
		worn, err := s.PublicBrand(context.Background(), account)
		builtins, _ := json.Marshal(map[string]any{"kits": builtinKits()})
		if err != nil || !bytes.Equal(worn, builtins) {
			t.Fatalf("PublicBrand(%s) is not the built-in kits: %.200s, %v", account, worn, err)
		}
		return
	}
	worn, err := s.PublicBrand(context.Background(), account)
	if err != nil || !bytes.Equal(worn, doc) {
		t.Fatalf("PublicBrand(%s) is not the company's: %.200s, %v", account, worn, err)
	}
	if got := idsOf(brandOf(t, s, account)); !slices.Equal(got, ids) {
		t.Fatalf("got %v, want %v", got, ids)
	}
}

func TestCompanyBrandWithNothingChosen(t *testing.T) {
	c, rows, files := newTestCatalog(t, testAccount)
	c.offer(t, "Harbor", true) // offered, but no default is chosen
	catalogOf(t, otherAccount, rows, files).offer(t, "Cove", true)
	s := publicService(rows, files)
	companyBrandIs(t, s, testAccount)
	companyBrandIs(t, s, otherAccount)
	companyBrandIs(t, &service{}, testAccount)
}

// The company of an account is that account's own: another account's kit is
// never answered as it, the primary account's included.
func TestCompanyBrandIsNeverAnotherAccounts(t *testing.T) {
	primary, rows, files := newTestCatalog(t, testAccount)
	harbor := primary.newKit(t, "Harbor")
	primary.choose(t, harbor)
	s := publicService(rows, files)
	nothing := func(account string) {
		t.Helper()
		if doc, err := s.CompanyBrand(context.Background(), account); err != nil || string(doc) != `{"kits":[]}` {
			t.Fatalf("CompanyBrand(%s): %.200s, %v", account, doc, err)
		}
	}
	companyBrandIs(t, s, testAccount, harbor.ID)
	nothing(otherAccount)
	// A default that cannot be shown is no default.
	rows.put(defaultConcept, defaultID(otherAccount), map[string]any{"accountId": otherAccount, "kitId": kitConcept + ":gone"})
	nothing(otherAccount)
	rows.put(defaultConcept, defaultID(otherAccount), map[string]any{"accountId": otherAccount, "kitId": harbor.ID})
	nothing(otherAccount)
	theirs := catalogOf(t, "v1:accounts:account:third", rows, files)
	cove := theirs.newKit(t, "Cove")
	theirs.choose(t, cove)
	companyBrandIs(t, s, "v1:accounts:account:third", cove.ID)
	companyBrandIs(t, s, testAccount, harbor.ID)
	nothing(otherAccount)
}

func TestCompanyBrandThatCannotBeReadOrAsked(t *testing.T) {
	failure := errors.New("storage unavailable")
	s := &service{reader: rowsReader{rows: newMemoryRows(), err: failure}}
	if doc, err := s.CompanyBrand(context.Background(), testAccount); !errors.Is(err, failure) || doc != nil {
		t.Fatalf("got %s, %v", doc, err)
	}
	if doc, err := s.CompanyBrand(context.Background(), "self "); !errors.Is(err, memql.ErrInvalidArgument) || doc != nil {
		t.Fatalf("got %s, %v", doc, err)
	}
}
