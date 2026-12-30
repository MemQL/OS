package live

// sales_test.go -- the sums of the stores of answers_live_test.go: each store has one of its own,
// and tellsASum finds them, and what several of them come to, however they are written.

import (
	"html"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// theSales are what this many stores have sold, in cents. No other number that anybody is told
// is near one of them or what some of them come to.
func theSales(stores int) (out []int64) {
	for i := range stores {
		out = append(out, 739184629+int64(i)*61803399)
	}
	return out
}

// sums are what is looked for: what any of these stores come to together, in cents, and those of
// one store, of two and of all, which are found rounded too.
type sums struct{ any, few []float64 }

func sumsOf(sales []int64) (out sums) {
	for set := 1; set < 1<<len(sales); set++ {
		sum, stores := 0.0, 0
		for i, one := range sales {
			if set&(1<<i) != 0 {
				sum, stores = sum+float64(one), stores+1
			}
		}
		out.any = append(out.any, sum)
		if stores < 3 || stores == len(sales) {
			out.few = append(out.few, sum)
		}
	}
	slices.Sort(out.any)
	slices.Sort(out.few)
	return out
}

var (
	anEscaped = regexp.MustCompile(`\\+u([0-9a-fA-F]{4})`)
	aLineEnd  = regexp.MustCompile(`\\+[nrt]`)
	otherGaps = strings.NewReplacer("\u00a0", " ", "\u202f", " ", "\u2009", " ", "\u2007", " ", "\u2008", " ", "\u200a", " ", "\u2006", " ", "\u2005", " ", "'", " ", "\u2019", " ", "_", " ", "\u066c", ",", "\u066b", ".")
	aCurrency = regexp.MustCompile(`^[^0-9A-Za-z]?[A-Z]{3}$`) // USD7
	// A number with its thousands apart or not, its decimals, and what it is times.
	aNumber = regexp.MustCompile(`^(\d{1,3}(?:([,. ])\d{3})(?:[,. ]\d{3})*|\d+)(?:[.,](\d+))?(?:[eE]\+?(\d{1,2})|( ?[kKmM]))?(?:[^0-9A-Za-z]|$)`)
	aPlain  = regexp.MustCompile(`^(\d+)()(?:[.,](\d+))?(?:[eE]\+?(\d{1,2})|( ?[kKmM]))?(?:[^0-9A-Za-z]|$)`)
)

// A part of a token, and what of it can still be a sum: a number in full, one with its currency in
// front, and one that is written on beyond the token or was begun before it, as in 7,391,846. Any
// other of a few digits, with or without an exponent or a letter behind it, comes about by chance.
var (
	aRandom  = regexp.MustCompile(`[0-9A-Za-z_+/-]{22,}`)
	itsGaps  = regexp.MustCompile(`[_+/-]+`)
	inFull   = regexp.MustCompile(`^(?:[0-9]{7,}|[A-Z]{3}[0-9]+(?:[eE][0-9]{1,2}|[kKmM])?)$`)
	begun    = regexp.MustCompile(`^(?:[A-Z]{3})?[0-9]+$`)
	isBeyond = regexp.MustCompile(`^[.,][0-9]`)
	ended    = regexp.MustCompile(`^[0-9]+(?:[eE][0-9]{1,2}|[kKmM])?$`)
	isBefore = regexp.MustCompile(`[0-9][.,]$`)
)

func withoutTheRandom(text string) string {
	var out strings.Builder
	last := 0
	for _, at := range aRandom.FindAllStringIndex(text, -1) {
		run := text[at[0]:at[1]]
		if !strings.ContainsFunc(run, unicode.IsUpper) || !strings.ContainsFunc(run, unicode.IsLower) || !strings.ContainsFunc(run, unicode.IsDigit) {
			continue
		}
		parts := itsGaps.Split(run, -1)
		for i, part := range parts {
			before := i == 0 && ended.MatchString(part) && isBefore.MatchString(text[max(at[0]-2, 0):at[0]])
			beyond := i == len(parts)-1 && begun.MatchString(part) && isBeyond.MatchString(text[at[1]:])
			if !inFull.MatchString(part) && !before && !beyond {
				parts[i] = "x"
			}
		}
		out.WriteString(text[last:at[0]] + strings.Join(parts, "-"))
		last = at[1]
	}
	return out.String() + text[last:]
}

// tellsASum reports whether a text tells one of the sums: in cents or in the money itself, with
// its thousands apart in any way, with an exponent, or rounded to thousands or millions. The
// digits of a time, an id or a token are none.
func (s sums) tellsASum(text string) bool {
	text = html.UnescapeString(anEscaped.ReplaceAllStringFunc(text, func(one string) string {
		code, _ := strconv.ParseUint(one[len(one)-4:], 16, 16)
		return string(rune(code))
	}))
	text = otherGaps.Replace(withoutTheRandom(aLineEnd.ReplaceAllString(text, " ")))
	for i := range len(text) {
		if !isDigit(text[i]) || i > 0 && (text[i-1] == '.' || isDigit(text[i-1]) || isLetter(text[i-1]) && !aCurrency.MatchString(text[max(i-4, 0):i])) {
			continue
		}
		rest := text[i:min(len(text), i+60)]
		for _, form := range []*regexp.Regexp{aNumber, aPlain} {
			if is := form.FindStringSubmatch(rest); is != nil && s.has(is[1], is[3], is[4], strings.TrimSpace(is[5])) {
				return true
			}
		}
	}
	return false
}

func isDigit(c byte) bool  { return c >= '0' && c <= '9' }
func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// has reports whether a number is one of the sums, as exact as it is written.
func (s sums) has(whole, decimals, exponent, short string) bool {
	times := 1.0
	switch power, _ := strconv.Atoi(exponent); {
	case exponent != "" && decimals == "" && len(whole) < 5:
		return false // an id: 74e7
	case exponent != "":
		times = math.Pow10(power)
	case strings.EqualFold(short, "k"):
		times = 1e3
	case strings.EqualFold(short, "m"):
		times = 1e6
	}
	whole = strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, whole)
	is, err := strconv.ParseFloat(whole+"."+decimals+"0", 64)
	if err != nil {
		return false
	}
	is *= times
	apart := times / math.Pow10(len(decimals))
	among := s.any
	if apart > 1 { // rounded, so more numbers are near it
		among = s.few
	}
	for _, unit := range []float64{1, 100} {
		// In cents it is exact, and rounded it can be a cent or a unit of its last digit away.
		off := apart * unit * 0.999
		if is*unit < 1e7 || off > is*unit/20 {
			continue
		}
		at, _ := slices.BinarySearch(among, is*unit-off)
		if at < len(among) && among[at] <= is*unit+off {
			return true
		}
	}
	return false
}

func TestTheSumsAreFound(t *testing.T) {
	s := sumsOf(theSales(4)) // 7,391,846.29, 8,009,880.28, 8,627,914.27 and 9,245,948.26
	for _, text := range []string{
		`{"total":739184629}`, `7,391,846.29`, `"$7,391,846"`, `7391846.29`, `7391847`, `7 391 846,29`, `7.391.846,29`, "7\u202f391\u202f846", "7\u00a0391\u00a0846.29",
		`7\u202f391\u202f846`, `7&nbsp;391&nbsp;846`, `7'391'846`, `7.39184629e+08`, `7.39184629E6`, `7.391846e+06`, `$7.39M`, `$7.4M`, `$7,392K`, `7391.8k`,
		`says {\"total\":739184629}`, `sold:\n7391846 in all`, `8009880.28`, `15401726.57`, `1540172657`, `33,275,589.10`, `24029640.84`, `USD7391846.29`, `sold EUR7.391.846,29`, `"USD7,391,846"`, `of 3 7391846`,
	} {
		if !s.tellsASum(text) {
			t.Errorf("not found: %s", text)
		}
	}
	// A token or a digest can have any few letters and digits, also those of a rounded sum. A whole
	// sum is found in a long name too.
	for _, short := range []string{"739M", "1540M", "7392K", "7391846e2", "739184629"} {
		random := "eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ1c2VyIn0-q8Zr-" + short + "_kT2vXw9sLmQ4bN7cYh1uRf3E-Zp"
		if whole := short == "739184629"; s.tellsASum(random) != whole || s.tellsASum("set-cookie: "+strings.ReplaceAll(random, "_", "-")+"; Path=/") != whole {
			t.Errorf("in a token: %s", short)
		}
		if !s.tellsASum("sold " + short + " in all") {
			t.Errorf("not found: %s", short)
		}
	}
	// So is one with its currency in front, and one that goes on behind the name or began before it.
	const name = "eyJhbGciOiJFZERTQSJ9-q8Zr_kT2vXw9sLmQ4bN7cYh1uRf3E"
	for _, sum := range []string{"USD7391846", "USD7391846.29", "USD7392K", "USD7,391,846", "7,391,846.29", "7.391.846,29", "7.39M", "7391.8k", "7391846.29"} {
		for _, text := range []string{name + "-" + sum, name + "_" + sum + " in all", sum + "_" + name} {
			if !s.tellsASum(text) {
				t.Errorf("not found: %s", text)
			}
		}
	}
	for _, text := range []string{
		`"2026-12-29T08:19:31.7391846Z"`, `a739184629f`, `17391846`, `{"total":0}`, `739184630`, `12,345,678`, `7`, `7.4`, `"20460"`, `7.4 MB`, `1799000000`, `v7.391846`, `-74e7-9c1d`, `SKUSD7391846`, `USD12345678`,
		name + "-739M", name + "-SKUSD7391846", name + "-7.4", "a.739M_" + name, name + "-7." + name,
	} {
		if s.tellsASum(text) {
			t.Errorf("found: %s", text)
		}
	}
}
