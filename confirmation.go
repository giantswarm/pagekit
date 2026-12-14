package pagekit

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Confirmation is the content of a page that asks the person to confirm an
// action before a service takes it, such as connecting an account. The page
// posts a form with the person's Decision to Action. All text is escaped.
type Confirmation struct {
	// Title is the browser tab title. It defaults to Heading.
	Title string
	// Heading is the question in a few words, such as "Connect GitHub?".
	Heading string
	// Summary says who and what the action is for, such as "GitHub will be
	// connected for jane@example.com".
	Summary string
	// Message says what continuing does.
	Message string
	// Warning tells the person to continue only if they started this
	// themselves. It defaults to "Only continue if you started this sign-in
	// yourself."
	Warning string
	// Action is the path on the page's own origin that the form posts to,
	// such as "/connect". It must start with a single "/".
	Action string
	// Fields are hidden form fields posted with the decision, such as the
	// state of a flow and an anti-forgery token.
	Fields map[string]string
	// ContinueLabel labels the button that confirms. It defaults to
	// "Continue".
	ContinueLabel string
	// CancelLabel labels the button that declines. It defaults to "Cancel".
	CancelLabel string
	// RedirectOrigins are the origins, such as "https://github.com", that
	// the response to Continue may redirect the browser to. Chromium-based
	// browsers apply the Content Security Policy's form-action to a form
	// submission's redirects, so an origin missing here stops the redirect.
	RedirectOrigins []string
}

// Decision is the person's answer on a confirmation page.
type Decision string

const (
	// Continue confirms the action.
	Continue Decision = "continue"
	// Cancel declines the action.
	Cancel Decision = "cancel"
)

// DecisionField is the name of the form field that carries the Decision.
const DecisionField = "decision"

// maxConfirmationBody caps the posted form: hidden fields plus the decision.
const maxConfirmationBody = 16 << 10

// ErrInvalidConfirmation is returned by ReadConfirmation for a request that
// is not a confirmation posted from the page's own origin.
var ErrInvalidConfirmation = errors.New("pagekit: invalid confirmation")

type confirmationForm struct {
	Action        string
	Fields        map[string]string
	Warning       string
	ContinueLabel string
	CancelLabel   string
	DecisionField string
	Continue      Decision
	Cancel        Decision
}

// RenderConfirmation writes c as an HTML response with status 200. The page
// needs no JavaScript. Its Content Security Policy lets the form post only to
// the page's own origin and the response redirect only to c.RedirectOrigins.
// An Action that is not a path on the page's own origin, or a redirect origin
// that is not an absolute http or https origin, renders a 500 response.
func RenderConfirmation(w http.ResponseWriter, c Confirmation) {
	formAction, err := formActionSources(c.RedirectOrigins)
	if err != nil || !isLocalPath(c.Action) {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	if c.Title == "" {
		c.Title = c.Heading
	}
	if c.Warning == "" {
		c.Warning = "Only continue if you started this sign-in yourself."
	}
	if c.ContinueLabel == "" {
		c.ContinueLabel = "Continue"
	}
	if c.CancelLabel == "" {
		c.CancelLabel = "Cancel"
	}

	setSecurityHeaders(w, strings.Replace(contentSecurityPolicy, "form-action 'none'", "form-action "+formAction, 1))
	// same-origin, not no-referrer: browsers then send the page's origin, not
	// "null", in the Origin header of its own form post, which
	// ReadConfirmation requires, and still send no referrer to other origins.
	w.Header().Set("Referrer-Policy", "same-origin")

	var buf bytes.Buffer
	err = pageTmpl.Execute(&buf, newPageData(Page{
		Title:   c.Title,
		Heading: c.Heading,
		Summary: c.Summary,
		Message: c.Message,
	}, false, &confirmationForm{
		Action:        c.Action,
		Fields:        c.Fields,
		Warning:       c.Warning,
		ContinueLabel: c.ContinueLabel,
		CancelLabel:   c.CancelLabel,
		DecisionField: DecisionField,
		Continue:      Continue,
		Cancel:        Cancel,
	}))
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	writeHTML(w, http.StatusOK, buf.Bytes())
}

// ReadConfirmation reads the form a confirmation page posted. origin is the
// page's own origin, such as "https://skill-manager.example.com". The request
// must be a POST whose Origin header, when sent, is origin ("null" is
// refused), and whose Sec-Fetch-Site header, when sent, is "same-origin". The decision must be Continue or Cancel. It returns the
// decision and the posted fields; checking the hidden fields, such as an
// anti-forgery token, is the caller's job. Every refusal wraps
// ErrInvalidConfirmation.
func ReadConfirmation(w http.ResponseWriter, r *http.Request, origin string) (Decision, url.Values, error) {
	if r.Method != http.MethodPost {
		return "", nil, fmt.Errorf("%w: method %s", ErrInvalidConfirmation, r.Method)
	}
	if o := r.Header.Get("Origin"); o != "" && o != origin {
		return "", nil, fmt.Errorf("%w: posted from another origin", ErrInvalidConfirmation)
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return "", nil, fmt.Errorf("%w: Sec-Fetch-Site %s", ErrInvalidConfirmation, site)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxConfirmationBody)
	if err := r.ParseForm(); err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrInvalidConfirmation, err)
	}
	switch d := Decision(r.PostForm.Get(DecisionField)); d {
	case Continue, Cancel:
		return d, r.PostForm, nil
	default:
		return "", nil, fmt.Errorf("%w: unknown decision", ErrInvalidConfirmation)
	}
}

// isLocalPath reports whether p is a path on the page's own origin: it starts
// with one "/" and has no scheme, host or backslash a browser could read as
// one.
func isLocalPath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\\\r\n\t") {
		return false
	}
	u, err := url.Parse(p)
	return err == nil && u.Scheme == "" && u.Host == ""
}

// formActionSources returns the form-action source list: the page's own
// origin and each redirect origin.
func formActionSources(origins []string) (string, error) {
	sources := []string{"'self'"}
	for _, o := range origins {
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil ||
			strings.ContainsAny(u.Host, " ;,'\"") {
			return "", fmt.Errorf("pagekit: redirect origin %q is not an http or https origin", o)
		}
		sources = append(sources, u.Scheme+"://"+u.Host)
	}
	return strings.Join(sources, " "), nil
}
