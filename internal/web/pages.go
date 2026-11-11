package web

import "time"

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

// keyPage shows a newly issued key, the only time it is ever shown. Next is
// where Continue goes.
type keyPage struct {
	Username string
	Key      string
	Next     string
}

func (keyPage) templateName() string { return "key" }
func (keyPage) Title() string        { return "Your access key" }

// homePage is the signed-in start page, empty until there is stock to show.
type homePage struct {
	Username string
}

func (homePage) templateName() string { return "home" }
func (homePage) Title() string        { return "Home" }
func (homePage) Section() string      { return "home" }

// accountPage lists the signed-in user's sessions.
type accountPage struct {
	Username string
	Sessions []sessionRow
	Error    string
}

// sessionRow is one session as the account page shows it.
type sessionRow struct {
	ID       int64
	Device   string
	SignedIn time.Time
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

// errorPage reports a failed request. With no Username it renders without
// the sidebar, so it also serves visitors who are not signed in.
type errorPage struct {
	Username string
	Status   int
	Message  string
}

func (errorPage) templateName() string { return "error" }
func (errorPage) Title() string        { return "Error" }
func (errorPage) Section() string      { return "" }
