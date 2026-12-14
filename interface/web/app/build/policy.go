package build

// Policy returns the Content-Security-Policy the page is served with: it
// loads only its own script, style, images and fonts, and images written into
// an address; it may call its own origin and each address in connect; and it
// cannot be framed, posted from or given another base.
func Policy(connect ...string) string {
	sources := "'self'"
	for _, c := range connect {
		sources += " " + c
	}
	return "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; " +
		"connect-src " + sources + "; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}
