package wholesale

// notice_text.go -- the words of the email that tells a store's team of an
// application. Company, name and address were typed by a stranger into an open
// form, so each keeps to its own line and none of them can lead to a page: a mail
// reader finds no address of one in them.

import (
	"regexp"
	"strings"
	"unicode"
)

// receivedNotice is the email that tells a store's team of a new application:
// plain text, with who applied, how to answer them and when they applied. What
// the store's own fields hold is never in it.
func receivedNotice(app map[string]any) (subject, text string) {
	address := trimmed(app["applicantEmail"])
	if !plainMailbox(address) {
		address = "left out, because it is not a plain address"
	}
	return "A new wholesale application", "Somebody applied for wholesale.\n\n" +
		"Company: " + typedText(app["companyName"]) + "\n" +
		"Name: " + typedText(app["applicantName"]) + "\n" +
		"Email: " + address + "\n" +
		"Applied: " + rowTime(app["submittedAt"]).UTC().Format("2 January 2006, 15:04 UTC") + "\n" +
		"Application: " + bareID(trimmed(app["id"])) + "\n\n" +
		"What to do: write to them from your own mailbox. They have had no email about it, " +
		"and a reply to this message does not reach them.\n"
}

// serverStart is how the name of a web or a file server begins, with a number
// too, as in www2. A mail reader may take it for one whatever follows.
const serverStart = `(?i:(www|ftp)\d*\.)`

// webAddress is what a mail reader could make a link of:
//   - a scheme with something after its colon, narrow or wide
//   - two names with a dot between them, or one of the three marks that browsers
//     read as a dot; vowel signs and symbols are parts of a name as letters are
//   - the start of a server's name, whatever follows it
//   - an email address, at a domain with a dot or a number with colons
//   - the number of four parts that a web server has
//   - the two slashes before a web server, or the two backslashes before a file
//     server
//
// It takes "J.Example" and "Re:Example" too, which loses a notice little: the
// application's id leads to the name. A phone number without dots stays: a mail
// reader may offer to call it, which leads to no page.
var webAddress = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*[:\x{ff1a}]\S` +
	`|\S[.\x{3002}\x{ff0e}\x{ff61}][\p{L}\p{M}\p{S}]{2,}|` + serverStart + `|\S@\S+[.:\x{3002}\x{ff0e}\x{ff61}]\S` +
	`|(\d{1,3}\.){3}\d|//\S|\\\\`)

// typedText is a typed value as a notice shows it: on one line and in its own
// order, since a line break, a control character and an invisible or turning
// mark are each a space, and left out when a web address may be in it.
func typedText(value any) string {
	text, plain := plainText(value)
	if !plain {
		return "left out, because part of it looks like a web address"
	}
	return text
}

// plainText is a typed value on one line and in its own order, and whether it is
// free of web addresses.
func plainText(value any) (text string, plain bool) {
	text = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.In(r, unicode.C, unicode.Zl, unicode.Zp) {
			return ' '
		}
		return r
	}, trimmed(value))), " ")
	return text, !webAddress.MatchString(text)
}
