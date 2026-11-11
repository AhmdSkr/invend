package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// hostile is markup a user could put in a field. Every page renders it, so the
// no-<script> check below also proves it is escaped.
const hostile = `"><script>alert(1)</script><style>`

var signedIn = time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC)

// samplePages holds one of every page, with the data that exercises it.
var samplePages = []struct {
	name string
	page page
	want []string
}{
	{name: "sign-in", page: signInPage{}, want: []string{`action="/sign-in"`, `name="username"`, `name="key"`, "Invend — Sign in"}},
	{name: "sign-in after a failure", page: signInPage{Username: hostile, Error: hostile}, want: []string{`role="alert"`, "&lt;script&gt;"}},
	{name: "setup", page: setupPage{Error: hostile}, want: []string{`action="/setup"`, `name="code"`, `name="username"`}},
	{name: "key", page: keyPage{Username: hostile, Key: "inu_" + strings.Repeat("ab", 32), Next: "/"}, want: []string{
		`value="inu_abab`, "readonly", "It will not be shown again", `href="/"`,
	}},
	{name: "home", page: homePage{Username: hostile}, want: []string{`action="/sign-out"`, `href="/account"`, "menu-active", "Home · Invend"}},
	{name: "account", page: accountPage{Username: hostile, Error: hostile, Sessions: []sessionRow{
		{ID: 1, Device: hostile, SignedIn: signedIn, LastUsed: signedIn, Current: true},
		{ID: 42, Device: "Firefox on Linux", SignedIn: signedIn, LastUsed: signedIn.Add(time.Hour)},
	}}, want: []string{
		`action="/sign-out"`, `href="/account"`, "This device", `action="/account/sessions/42/end"`,
		`action="/account/sessions/end-others"`, `action="/account/key"`, "1 Mar 2026, 10:30 UTC", `datetime="2026-03-01T09:30:00Z"`,
	}},
	{name: "error, signed in", page: errorPage{Username: "root", Status: 404, Message: hostile}, want: []string{"Error 404", `action="/sign-out"`}},
	{name: "error, signed out", page: errorPage{Status: 403, Message: "Forbidden"}, want: []string{"Error 403"}},
}

func renderPage(t *testing.T, p page) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := sitePages.render(rec, http.StatusOK, p); err != nil {
		t.Fatalf("render: %v", err)
	}
	return rec
}

func TestEveryTemplateHasASample(t *testing.T) {
	sampled := map[string]bool{}
	for _, s := range samplePages {
		sampled[s.page.templateName()] = true
	}
	for name := range sitePages.pages {
		if !sampled[name] {
			t.Errorf("template %q has no sample page", name)
		}
	}
}

// eventHandler finds an on*= attribute, such as onclick, inside a tag.
var eventHandler = regexp.MustCompile(`(?i)<[^>]*\son[a-z]+\s*=`)

func TestPagesRender(t *testing.T) {
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			rec := renderPage(t, tt.page)
			body := rec.Body.String()

			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			// The pages must work under a CSP that allows no inline script or style.
			for _, banned := range []string{"<script", "style=", "<style", "javascript:"} {
				if strings.Contains(strings.ToLower(body), banned) {
					t.Errorf("page contains %q", banned)
				}
			}
			if m := eventHandler.FindString(body); m != "" {
				t.Errorf("page has an event handler attribute: %q", m)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
		})
	}
}

func TestSignedOutErrorHasNoNavigation(t *testing.T) {
	body := renderPage(t, errorPage{Status: 404, Message: "Not found"}).Body.String()
	for _, absent := range []string{"drawer", "/sign-out", "/account"} {
		if strings.Contains(body, absent) {
			t.Errorf("signed-out page contains %q", absent)
		}
	}
}

var staticRef = regexp.MustCompile(`(?:href|src)="(/static/[^"]+)"`)

func TestPageAssetsResolve(t *testing.T) {
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			refs := staticRef.FindAllStringSubmatch(renderPage(t, tt.page).Body.String(), -1)
			if len(refs) == 0 {
				t.Fatal("page links no static files")
			}
			for _, ref := range refs {
				if rec := serveStatic(t, ref[1], ""); rec.Code != http.StatusOK {
					t.Errorf("GET %s = %d, want 200", ref[1], rec.Code)
				}
			}
		})
	}
}

// wrongData pairs a template with data it cannot render.
type wrongData struct{}

func (wrongData) templateName() string { return "account" }

type unknownPage struct{}

func (unknownPage) templateName() string { return "nothing" }

func TestRenderFailureSendsNoPartialPage(t *testing.T) {
	for _, p := range []page{wrongData{}, unknownPage{}} {
		rec := httptest.NewRecorder()
		if err := sitePages.render(rec, http.StatusOK, p); err == nil {
			t.Errorf("render(%T) succeeded, want an error", p)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("render(%T) status = %d, want 500", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<") {
			t.Errorf("render(%T) sent markup: %q", p, rec.Body.String())
		}
	}
}

func TestRenderSendsTheStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := sitePages.render(rec, http.StatusUnauthorized, signInPage{Error: "Wrong username or key."}); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}
