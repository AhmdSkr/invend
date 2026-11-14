package web

import (
	"html/template"
	"net/http"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
)

// viewer is who a page inside the layout is shown to. Every layout page
// embeds one: the layout reads it for the navbar and for which sidebar
// entries to offer. A zero viewer gets the signed-out shell.
type viewer struct {
	Username string
	IsRoot   bool
}

// page is the data of one page. Each type names its template file, so a
// handler cannot pair a page with data of the wrong shape.
type page interface {
	templateName() string
}

// signInPage is the sign-in form. Username is kept after a failed attempt so
// only the key has to be typed again.
type signInPage struct {
	Username string
	Error    string
}

func (signInPage) templateName() string { return "sign-in" }
func (signInPage) Title() string        { return "Sign in" }

// setupPage creates the root account on first run.
type setupPage struct {
	Username string
	Error    string
}

func (setupPage) templateName() string { return "setup" }
func (setupPage) Title() string        { return "Set up" }

// newKey is a key just issued, the only time it is ever shown. Owner is
// whose key it is. IsOwn says it is the viewer's own, which the key page
// shows; a key root issued to someone else is shown above the users table.
type newKey struct {
	Owner string
	Key   string
	IsOwn bool
}

// QR draws the key as a QR code, for a phone to read it from the screen.
func (k newKey) QR() (template.HTML, error) { return qrSVG(k.Key) }

// toast is a message about the whole page, shown in a corner above it.
// IsError marks a refusal or failure; any other is a success.
type toast struct {
	Text    string
	IsError bool
}

// keyPage shows the viewer their own new key. Next is where Continue goes.
type keyPage struct {
	viewer
	newKey
	Next string
}

func (keyPage) templateName() string { return "key" }
func (keyPage) Title() string        { return "Account" }
func (keyPage) Section() string      { return "account" }

// homePage is the signed-in start page, empty until there is stock to show.
type homePage struct {
	viewer
}

func (homePage) templateName() string { return "home" }
func (homePage) Title() string        { return "Home" }
func (homePage) Section() string      { return "home" }

// accountPage lists the signed-in user's sessions and API tokens. Toasts
// are its messages. TokenLabel, TokenScope and TokenExpiry fill the new
// token form: its defaults, or what a refused one sent.
type accountPage struct {
	viewer
	Sessions    []sessionRow
	Tokens      tokenList
	Toasts      []toast
	TokenLabel  string
	TokenScope  string
	TokenExpiry string
}

// sessionRow is one session as the account page shows it.
type sessionRow struct {
	ID       int64
	Device   string
	Started  time.Time
	LastUsed time.Time
	Current  bool // the session viewing the page, which has no End button
}

func (accountPage) templateName() string { return "account" }
func (accountPage) Title() string        { return "Account" }
func (accountPage) Section() string      { return "account" }

// HasOtherSessions says whether "End all other sessions" has anything to end.
func (p accountPage) HasOtherSessions() bool {
	for _, s := range p.Sessions {
		if !s.Current {
			return true
		}
	}
	return false
}

// errorPage reports a failed request: an icon, the status, a heading, one
// sentence and where to go next. Signed in, it shows inside the layout; with a
// zero viewer it shows on its own card, with no navigation, so it also serves
// visitors who are not signed in. Message replaces the status's own sentence,
// except on a server error, which never says more than that one happened.
type errorPage struct {
	viewer
	Status  int
	Message string
	// custom, when set, presents the status in place of its usual entry in
	// problems, for a status that means more than one thing, such as a gone
	// key and a gone token.
	custom *problem
}

func (errorPage) templateName() string { return "error" }
func (p errorPage) Title() string      { return p.problem().title }
func (errorPage) Section() string      { return "" }

// ShortTitle is the heading cut to fit the top bar on a phone, beside the
// menu button and the viewer's name; the card and the tab show the full one.
func (p errorPage) ShortTitle() string { return p.problem().short }

// problem is how the error page presents one status: its heading, the short
// form of it for the top bar, an icon from shell/icons.html, the theme colour
// the icon is tinted with, and the sentence shown when the handler gives
// none.
type problem struct {
	title   string
	short   string
	icon    string
	tone    string
	message string
}

// problems holds every status the error page is shown for. Any other gets
// the fallback for its class.
var problems = map[int]problem{
	http.StatusBadRequest:            {title: "Request not understood", short: "Bad request", icon: "alert", tone: "warning", message: "The request could not be read."},
	http.StatusUnauthorized:          {title: "Sign in needed", short: "Sign in needed", icon: "lock", tone: "primary", message: "Sign in to see this page."},
	http.StatusForbidden:             {title: "Not allowed", short: "Not allowed", icon: "blocked", tone: "error", message: "This request was refused."},
	http.StatusNotFound:              {title: "Page not found", short: "Not found", icon: "search", tone: "primary", message: noSuchPage},
	http.StatusMethodNotAllowed:      {title: "Not available this way", short: "Not available", icon: "alert", tone: "warning", message: "This page cannot be opened this way."},
	http.StatusGone:                  {title: "Key no longer available", short: "Key gone", icon: "key", tone: "warning", message: keyGone},
	http.StatusRequestEntityTooLarge: {title: "Request too large", short: "Too large", icon: "alert", tone: "warning", message: "The request is too large."},
	http.StatusTooManyRequests:       {title: "Too many attempts", short: "Too many tries", icon: "clock", tone: "warning", message: tooManyAttempts},
	http.StatusInternalServerError:   {title: "Something went wrong", short: "Server error", icon: "warning", tone: "error", message: serverFault},
}

// otherProblem is the fallback for a refused request with no entry of its own.
var otherProblem = problem{title: "Request not completed", short: "Not completed", icon: "alert", tone: "warning", message: "The request could not be completed."}

// serverFault is all a server error ever tells the client.
const serverFault = "The server could not finish this request. Try again in a moment."

func (p errorPage) problem() problem {
	if p.custom != nil {
		return *p.custom
	}
	if pr, ok := problems[p.Status]; ok {
		return pr
	}
	if p.Status >= http.StatusInternalServerError {
		return problems[http.StatusInternalServerError]
	}
	return otherProblem
}

// Icon names the icon in shell/icons.html that fits the status.
func (p errorPage) Icon() string { return p.problem().icon }

// Tone is the theme colour the icon is tinted with.
func (p errorPage) Tone() string { return p.problem().tone }

// Explanation is the page's one sentence. A server error always gets the
// same fixed one, whatever the handler passed, so no detail of the fault
// reaches the client.
func (p errorPage) Explanation() string {
	if p.Message == "" || p.Status >= http.StatusInternalServerError {
		return p.problem().message
	}
	return p.Message
}

// action is a link the error page offers, the first one as the primary button.
type action struct {
	Label     string
	Href      string
	IsPrimary bool
}

// Actions are where the page offers to go next. Signed out, that is only
// signing in: every other page leads there anyway. A gone key leads to the
// account page, where a new one is issued, and root also to the users page;
// anything else leads home.
func (p errorPage) Actions() []action {
	if p.Username == "" {
		return []action{{Label: "Sign in", Href: "/sign-in", IsPrimary: true}}
	}
	if p.Status != http.StatusGone {
		return []action{{Label: "Back to home", Href: "/", IsPrimary: true}}
	}
	actions := []action{{Label: "Go to Account", Href: "/account", IsPrimary: true}}
	if p.IsRoot {
		actions = append(actions, action{Label: "Go to Users", Href: "/users"})
	}
	return append(actions, action{Label: "Back to home", Href: "/"})
}

// usersPage lists every user, for root to manage. Toasts are its messages.
// AddName refills the add form after a refused add, so a typo is fixed rather
// than retyped. NewKey is a key root just issued to someone, shown above the
// table this once.
type usersPage struct {
	viewer
	Users   []auth.User
	Pager   pager
	Toasts  []toast
	AddName string
	NewKey  *newKey
}

func (usersPage) templateName() string { return "users" }
func (usersPage) Title() string        { return "Users" }
func (usersPage) Section() string      { return "users" }

// tokenPage shows the viewer an API token they just made, the only time it
// is ever shown.
type tokenPage struct {
	viewer
	Label  string
	Scope  auth.Scope
	Secret string
}

func (tokenPage) templateName() string { return "token" }
func (tokenPage) Title() string        { return "Account" }
func (tokenPage) Section() string      { return "account" }

// ScopeName is the token's scope as the pages word it.
func (p tokenPage) ScopeName() string { return scopeName(p.Scope) }

// tokenList is one user's API tokens, a page at a time, as the account
// page and root's page of a user's tokens both show them. Base is the path
// a token's revoke posts under, as Base/<id>/revoke. Owner names whose
// tokens they are, empty for the viewer's own.
type tokenList struct {
	Rows  []tokenRow
	Pager pager
	Base  string
	Owner string
}

// tokenRow is one API token as the tokens table shows it. Status is as of
// when the page was made.
type tokenRow struct {
	ID       int64
	Label    string
	Scope    auth.Scope
	Created  time.Time
	Expires  time.Time // zero for a token that never expires
	LastUsed time.Time // zero for one never used
	Status   auth.TokenStatus
}

// ScopeName is the token's scope as the pages word it.
func (r tokenRow) ScopeName() string { return scopeName(r.Scope) }

// Live says the token still works, so it can be revoked.
func (r tokenRow) Live() bool { return r.Status == auth.TokenLive }

// StatusName is the status as the table words it.
func (r tokenRow) StatusName() string {
	switch r.Status {
	case auth.TokenLive:
		return "Live"
	case auth.TokenExpired:
		return "Expired"
	}
	return "Revoked"
}

// StatusTone is the cell-tint colour of the status: a working token in the
// success colour, an expired one in warning, a revoked one in neutral.
func (r tokenRow) StatusTone() string {
	switch r.Status {
	case auth.TokenLive:
		return "cell-success"
	case auth.TokenExpired:
		return "cell-warning"
	}
	return "cell-neutral"
}

func scopeName(s auth.Scope) string {
	if s == auth.ScopeReadWrite {
		return "Read and write"
	}
	return "Read"
}

// userTokensPage lists one user's API tokens, for root to revoke them.
type userTokensPage struct {
	viewer
	User   auth.User
	Tokens tokenList
}

func (userTokensPage) templateName() string { return "user-tokens" }
func (p userTokensPage) Title() string      { return "Tokens of " + p.User.Name }
func (userTokensPage) Section() string      { return "users" }
