package pagekit_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/giantswarm/pagekit"
)

const (
	pageOrigin   = "https://skill-manager.example.com"
	headerOrigin = "Origin"
	headerSite   = "Sec-Fetch-Site"
	fieldState   = "state"
)

var decisionContinue = []string{string(pagekit.Continue)}

func connectGitHub() pagekit.Confirmation {
	return pagekit.Confirmation{
		Heading:         "Connect GitHub?",
		Summary:         "GitHub will be connected for jane@example.com",
		Message:         "skill-manager keeps the access GitHub grants and uses it only for you.",
		Action:          "/connect",
		Fields:          map[string]string{fieldState: "s1", "token": "t1"},
		ContinueLabel:   "Connect",
		RedirectOrigins: []string{"https://github.com"},
	}
}

func TestRenderConfirmation_WritesForm(t *testing.T) {
	rec := httptest.NewRecorder()

	pagekit.RenderConfirmation(rec, connectGitHub())

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	body := rec.Body.String()
	require.Contains(t, body, "<title>Connect GitHub?</title>")
	require.Contains(t, body, "<h1>Connect GitHub?</h1>")
	require.Contains(t, body, "GitHub will be connected for jane@example.com")
	require.Contains(t, body, `<form class="measure" method="post" action="/connect">`)
	require.Contains(t, body, `<input type="hidden" name="state" value="s1">`)
	require.Contains(t, body, `<input type="hidden" name="token" value="t1">`)
	require.Contains(t, body, `name="decision" value="cancel">Cancel</button>`)
	require.Contains(t, body, `name="decision" value="continue">Connect</button>`)
	require.Contains(t, body, "Only continue if you started this sign-in yourself.")
}

func TestRenderConfirmation_WorksWithoutJavaScript(t *testing.T) {
	rec := httptest.NewRecorder()

	pagekit.RenderConfirmation(rec, connectGitHub())

	require.NotContains(t, rec.Body.String(), "<script")
	require.NotContains(t, rec.Body.String(), "disabled")
	require.NotContains(t, rec.Header().Get("Content-Security-Policy"), "script-src")
}

func TestRenderConfirmation_AllowsFormPostsOnlyToItsOriginAndRedirects(t *testing.T) {
	rec := httptest.NewRecorder()

	pagekit.RenderConfirmation(rec, connectGitHub())

	csp := rec.Header().Get("Content-Security-Policy")
	require.Contains(t, csp, "form-action 'self' https://github.com;")
	require.Contains(t, csp, "frame-ancestors 'none'")
	require.Contains(t, csp, "default-src 'none'")
	require.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"))
	require.Equal(t, "same-origin", rec.Header().Get("Referrer-Policy"))
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
}

func TestRenderConfirmation_EscapesText(t *testing.T) {
	c := connectGitHub()
	c.Summary = "<script>alert(1)</script>"
	c.Fields = map[string]string{fieldState: `"><script>`}
	rec := httptest.NewRecorder()

	pagekit.RenderConfirmation(rec, c)

	body := rec.Body.String()
	require.NotContains(t, body, "<script>")
	require.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;")
	require.Contains(t, body, `value="&#34;&gt;&lt;script&gt;"`)
}

func TestRenderConfirmation_LoadsNothingExternal(t *testing.T) {
	rec := httptest.NewRecorder()

	pagekit.RenderConfirmation(rec, connectGitHub())

	refs := regexp.MustCompile(`(?:src|srcset|href)="([^"]*)"`).FindAllStringSubmatch(rec.Body.String(), -1)
	require.NotEmpty(t, refs)
	for _, ref := range refs {
		require.True(t, strings.HasPrefix(ref[1], "data:"), "page references %.60q", ref[1])
	}
}

func TestRenderConfirmation_RefusesUnsafeConfiguration(t *testing.T) {
	testCases := []struct {
		name   string
		modify func(*pagekit.Confirmation)
	}{
		{name: "absolute action", modify: func(c *pagekit.Confirmation) { c.Action = "https://evil.example/connect" }},
		{name: "scheme-relative action", modify: func(c *pagekit.Confirmation) { c.Action = "//evil.example/connect" }},
		{name: "backslash action", modify: func(c *pagekit.Confirmation) { c.Action = "/\\evil.example" }},
		{name: "javascript action", modify: func(c *pagekit.Confirmation) { c.Action = "javascript:alert(1)" }},
		{name: "empty action", modify: func(c *pagekit.Confirmation) { c.Action = "" }},
		{name: "redirect origin with path", modify: func(c *pagekit.Confirmation) { c.RedirectOrigins = []string{"https://github.com/login"} }},
		{name: "redirect origin without scheme", modify: func(c *pagekit.Confirmation) { c.RedirectOrigins = []string{"github.com"} }},
		{name: "redirect origin with another scheme", modify: func(c *pagekit.Confirmation) { c.RedirectOrigins = []string{"data:text/html,x"} }},
		{name: "redirect origin injecting a directive", modify: func(c *pagekit.Confirmation) { c.RedirectOrigins = []string{"https://github.com; script-src *"} }},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c := connectGitHub()
			tc.modify(&c)
			rec := httptest.NewRecorder()

			pagekit.RenderConfirmation(rec, c)

			require.Equal(t, http.StatusInternalServerError, rec.Code)
			require.NotContains(t, rec.Body.String(), "<form")
		})
	}
}

func postConfirmation(form url.Values, headers map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, pageOrigin+"/connect", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

func TestReadConfirmation_ReturnsDecisionAndFields(t *testing.T) {
	testCases := []struct {
		name    string
		headers map[string]string
		want    pagekit.Decision
	}{
		{name: "continue from own origin", headers: map[string]string{headerOrigin: pageOrigin, headerSite: "same-origin"}, want: pagekit.Continue},
		{name: "continue without fetch headers", headers: nil, want: pagekit.Continue},
		{name: "cancel", headers: map[string]string{headerOrigin: pageOrigin}, want: pagekit.Cancel},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			form := url.Values{pagekit.DecisionField: {string(tc.want)}, fieldState: {"s1"}}
			rec := httptest.NewRecorder()

			decision, fields, err := pagekit.ReadConfirmation(rec, postConfirmation(form, tc.headers), pageOrigin)

			require.NoError(t, err)
			require.Equal(t, tc.want, decision)
			require.Equal(t, "s1", fields.Get(fieldState))
		})
	}
}

func TestReadConfirmation_RefusesForgedOrMalformedPosts(t *testing.T) {
	testCases := []struct {
		name    string
		request func() *http.Request
	}{
		{name: "GET", request: func() *http.Request {
			return httptest.NewRequest(http.MethodGet, pageOrigin+"/connect?decision=continue", nil)
		}},
		{name: "another origin", request: func() *http.Request {
			return postConfirmation(url.Values{pagekit.DecisionField: decisionContinue}, map[string]string{headerOrigin: "https://evil.example"})
		}},
		{name: "null origin", request: func() *http.Request {
			return postConfirmation(url.Values{pagekit.DecisionField: decisionContinue}, map[string]string{headerOrigin: "null"})
		}},
		{name: "cross-site fetch", request: func() *http.Request {
			return postConfirmation(url.Values{pagekit.DecisionField: decisionContinue}, map[string]string{headerOrigin: "null", headerSite: "cross-site"})
		}},
		{name: "unknown decision", request: func() *http.Request {
			return postConfirmation(url.Values{pagekit.DecisionField: {"yes"}}, nil)
		}},
		{name: "no decision", request: func() *http.Request {
			return postConfirmation(url.Values{fieldState: {"s1"}}, nil)
		}},
		{name: "oversized body", request: func() *http.Request {
			return postConfirmation(url.Values{pagekit.DecisionField: decisionContinue, "pad": {strings.Repeat("a", 32<<10)}}, nil)
		}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()

			_, _, err := pagekit.ReadConfirmation(rec, tc.request(), pageOrigin)

			require.ErrorIs(t, err, pagekit.ErrInvalidConfirmation)
		})
	}
}
