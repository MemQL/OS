package shopper

import "net/http"

// The page a visitor sees when a request is refused before any construct runs.
//
// A form declares RedirectError, so a refusal a construct makes sends the
// visitor to the site's own error page with a reason. These few refusals come
// before the declaration is resolved, on purpose: a rate limit that went on
// first would not be a rate limit, and a size cap that went on first would not
// be a cap. With no declared page to send anyone to, the choice is between this
// page and a bare status line, and a blank 429 looks like a broken site.
//
// The page appears on a site's own domain, in the middle of a design somebody
// made with care, to a visitor who has never heard of MemQL, so it effaces
// itself:
//
//   - No palette of its own: color-scheme light dark and the Canvas and
//     CanvasText system colors adopt the visitor's operating system.
//   - Anchored high at a comfortable measure, not centred: a short message
//     centred vertically is a takeover.
//   - Two type sizes, one hairline, no card, no accent, no shadow.
//   - No brand, no product name, no site name.
//
// The reason code is a header, not page furniture: the visitor cannot act on
// "rate_limited" and the site's operator cannot act without it.
//
// Every string below is a constant. Nothing from the request, the site or the
// form reaches the markup, so there is nothing to escape and no way to get the
// escaping wrong on a page served on somebody else's origin.

// refusalPage is one refusal the handler can answer before a construct runs.
type refusalPage struct {
	// code is for the operator, on a header. Never rendered.
	code string
	// status is what the browser is told.
	status int
	// message says what happened, and remedy what to do about it.
	message string
	remedy  string
}

var (
	tooLarge = refusalPage{
		code:    "too_large",
		status:  http.StatusRequestEntityTooLarge,
		message: "That submission was too long to accept.",
		remedy:  "Shorten it and send it again.",
	}
	rateLimited = refusalPage{
		code:    "rate_limited",
		status:  http.StatusTooManyRequests,
		message: "Too many requests have come from this connection.",
		remedy:  "Wait a minute, then try again.",
	}
	// One message for several causes, deliberately: a site with no owner, a site
	// with no store and the wrong method are different facts, and telling them
	// apart would tell somebody probing the site which to work on. The header
	// carries the same single code for the same reason.
	notAvailable = refusalPage{
		code:    "not_available",
		status:  http.StatusNotFound,
		message: "This form is not accepting submissions.",
		remedy:  "Go back to the page you came from and try again later.",
	}
	// A form post from another site, which a browser marks itself.
	crossOrigin = refusalPage{
		code:    "origin",
		status:  http.StatusForbidden,
		message: "That submission did not come from this site.",
		remedy:  "Go back to the page you came from and send it from there.",
	}
)

// refusalHeader names the refusal for whoever operates the site.
const refusalHeader = "X-Memql-Shopper-Refusal"

// refuse answers with k's page.
func refuse(w http.ResponseWriter, k refusalPage) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set(refusalHeader, k.code)
	// Not indexable: a crawler that reached this page must not put "not accepting
	// submissions" into a search result for the site.
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Cache-Control", "no-store")
	// The page has no script, image, font or form, and declares exactly that.
	// style-src 'unsafe-inline' is the one allowance, and carries no risk: there
	// is no dynamic content for it to reflect.
	h.Set("Content-Security-Policy",
		"default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(k.status)
	_, _ = w.Write([]byte(document(k)))
}

func document(k refusalPage) string {
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>` + k.message + `</title>
<style>
  :root { color-scheme: light dark; }
  html { -webkit-text-size-adjust: 100%; }
  body {
    margin: 0;
    background: Canvas;
    color: CanvasText;
    font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
    font-size: 100%;
  }
  main {
    /* Anchored high at a comfortable measure, not centred in the viewport:
       a short notice centred vertically reads as a page takeover. */
    max-width: 34rem;
    margin: 0 auto;
    padding: 4.5rem 1.5rem 3rem;
  }
  h1 {
    font-size: 1.3125rem;
    line-height: 1.4;
    font-weight: 600;
    letter-spacing: -0.006em;
    margin: 0 0 0.75rem;
  }
  p {
    font-size: 1rem;
    line-height: 1.6;
    margin: 0;
    /* The remedy is quieter than the fact, without becoming grey-on-grey:
       a relative alpha keeps the ratio in both themes. */
    color: color-mix(in srgb, CanvasText 78%, Canvas);
  }
  hr {
    border: 0;
    border-top: 1px solid color-mix(in srgb, CanvasText 18%, Canvas);
    margin: 2rem 0 1.25rem;
  }
  a {
    /* CanvasText at full strength with an underline: the one action ranks second,
       behind the headline and ahead of the explanation, and the link still
       adopts the visitor's own theme. The LinkText system color is not used:
       against a dark Canvas it is harsh and low contrast, and the page then
       reads as unstyled. */
    color: CanvasText;
    text-decoration-thickness: 1px;
    text-underline-offset: 3px;
  }
  a:hover {
    text-decoration-thickness: 2px;
  }
  a:focus-visible {
    outline: 2px solid CanvasText;
    outline-offset: 3px;
    border-radius: 2px;
  }
  @media (max-width: 30rem) {
    main { padding-top: 2.5rem; }
  }
</style>
</head>
<body>
<main>
  <h1>` + k.message + `</h1>
  <p>` + k.remedy + `</p>
  <hr>
  <p><a href="/">Go to the home page</a></p>
</main>
</body>
</html>
`
}
