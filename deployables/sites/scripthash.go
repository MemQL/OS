package sites

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"golang.org/x/net/html"
)

// Leave room for the rest of the headers in a 4 KiB ingress buffer. If the
// document needs more space, keep the original self-only script policy.
const maxScriptHashBytes = 3072

// inlineScriptHashes hashes the script text as HTML interprets it, including
// newline normalization. Only the resolved bundle document can add sources.
func inlineScriptHashes(doc []byte) string {
	z := html.NewTokenizer(bytes.NewReader(doc))
	var hashes strings.Builder
	seen := make(map[[sha256.Size]byte]bool)
	templates := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return hashes.String()
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) == "template" && templates > 0 {
				templates--
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, attrs := z.TagName()
			if string(name) == "template" {
				templates++
			}
			if templates > 0 || string(name) != "script" || !inlineJavaScript(z, attrs) {
				continue
			}
			if z.Next() != html.TextToken {
				continue
			}
			body := z.Text()
			if len(bytes.TrimSpace(body)) == 0 {
				continue
			}
			sum := sha256.Sum256(body)
			if z.Next() != html.EndTagToken || seen[sum] {
				continue
			}
			seen[sum] = true
			if hashes.Len() != 0 {
				hashes.WriteByte(' ')
			}
			hashes.WriteString("'sha256-")
			hashes.WriteString(base64.StdEncoding.EncodeToString(sum[:]))
			hashes.WriteByte('\'')
			if hashes.Len() > maxScriptHashBytes {
				return ""
			}
		}
	}
}

func inlineJavaScript(z *html.Tokenizer, attrs bool) bool {
	var kind, language string
	for attrs {
		key, value, more := z.TagAttr()
		attrs = more
		switch string(key) {
		case "src":
			return false
		case "type":
			kind = strings.ToLower(strings.TrimSpace(string(value)))
		case "language":
			language = strings.ToLower(strings.TrimSpace(string(value)))
		}
	}
	switch kind {
	case "":
		return language == "" || language == "javascript"
	case "module", "text/javascript", "application/javascript", "text/ecmascript", "application/ecmascript":
		return true
	default:
		return false
	}
}
