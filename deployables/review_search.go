package deployables

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MemQL/Engine/component/memql"
)

func reviewSearch(section, selection string, value any) (string, error) {
	if value == nil {
		return "", nil
	}
	term, ok := value.(string)
	switch section {
	case "reviews", "reviewWork", "waitingReviews", "publishedReviews", "declinedReviews", "removedReviews", "reviewFollowup", "reviewLog":
	default:
		return "", memql.ErrInvalidArgument
	}
	if !ok || selection != "" || !utf8.ValidString(term) || utf8.RuneCountInString(term) > 80 {
		return "", memql.ErrInvalidArgument
	}
	if strings.IndexFunc(term, func(r rune) bool {
		return unicode.IsOneOf([]*unicode.RangeTable{unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp}, r)
	}) >= 0 {
		return "", memql.ErrInvalidArgument
	}
	return strings.TrimSpace(term), nil
}

// A continuation detects filter drift. It conveys no authority. All reads
// still check the caller, active store binding and row scope independently.
type reviewFilter struct {
	account, site, store, section, term string
}

func (f reviewFilter) cursor(key string) string {
	if f.term == "" {
		return key
	}
	digest := sha256.Sum256([]byte(strings.Join([]string{f.account, f.site, f.store, f.section, f.term, key}, "\x00")))
	return fmt.Sprintf("f.%x.%s", digest, key)
}

func (f reviewFilter) resume(after string) (string, error) {
	if after == "" {
		return "", nil
	}
	key := after
	if f.term != "" {
		if len(after) > 195 {
			return "", inventoryDenied
		}
		key = after[strings.LastIndexByte(after, '.')+1:]
	}
	if !inventoryID.MatchString(key) || f.cursor(key) != after {
		return "", inventoryDenied
	}
	return key, nil
}

// Literal substring matching keeps percent and underscore ordinary text.
// Both totals and pages use the same filter. No buyer or writer fields.
const reviewMatch = ` AND ($4='' OR strpos(lower(product),lower($4))>0 OR strpos(lower(title),lower($4))>0) `
const decisionMatch = ` AND ($4='' OR strpos(lower(r.product),lower($4))>0 OR strpos(lower(r.title),lower($4))>0
 OR strpos(lower(d.action),lower($4))>0 OR strpos(lower(d.reason),lower($4))>0
 OR strpos(lower(replace(d.reason,'_',' ')),lower($4))>0 OR d.action=ANY(string_to_array($5,','))) `

// Match the same labels shown by the interface, including aliases such
// as "Flag for attention" for the stored escalation code.
func (f reviewFilter) actions() string {
	var codes []string
	for code, label := range reviewActionLabels {
		if strings.Contains(strings.ToLower(label), strings.ToLower(f.term)) {
			codes = append(codes, code)
		}
	}
	return strings.Join(codes, ",")
}
