package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
)

// userStale is what a form says when its user changed since the page was
// loaded.
const userStale = "This user changed since the page was loaded. Check it and try again."

const invalidUsername = "A username is 1 to 32 letters, digits, dots, underscores or hyphens."

// usersTable is the name of the paged users table.
const usersTable = "users"

// usersPath is the users page.
const usersPath = "/users"

const (
	// refusalCookie names the waiting refusal to show.
	refusalCookie = "__Host-refusal"
	// refusalWait is how long a refusal waits to be shown: only for the
	// redirect that follows its POST.
	refusalWait = time.Minute
	// maxWaitingRefusals bounds the refusal store.
	maxWaitingRefusals = 1000
	// maxRefilledName is the longest refused name the add form is refilled
	// with. The field takes 32 characters; a longer name was not typed there,
	// and is not kept.
	maxRefilledName = 128
)

// refusal is a change auth refused, waiting for the page the redirect leads
// to: what to say, then parts of it that may name times, the path of that
// page, so no other page takes it, the text to refill the form with, such as
// the name of a refused add, and the choices its selects had, by field name.
// A choice is kept only when it is one the form offers, so the page never
// echoes what the request made up.
type refusal struct {
	message string
	parts   []messagePart
	page    string
	refill  string
	picks   map[string]string
}

// refusalOn says whether a waiting refusal is for the page at path.
func refusalOn(path string) func(refusal) bool {
	return func(re refusal) bool { return re.page == path }
}

// newRefusalStore holds refusals between the POST that was refused and the
// GET of the page that says so, once.
func newRefusalStore(limit int) *onceStore[refusal] {
	return newOnceStore[refusal](refusalCookie, refusalWait, limit)
}

// requireRoot lets only root through. Any other signed-in user gets the
// error page an unknown address gets, before the form is read, so the
// request changes nothing and the page does not show that it exists.
func (s *site) requireRoot(next http.HandlerFunc) http.Handler {
	return s.requireSession(func(w http.ResponseWriter, r *http.Request) {
		if who, _ := userFrom(r.Context()); !who.user.IsRoot {
			s.renderError(w, r, http.StatusNotFound, noSuchPage)
			return
		}
		next(w, r)
	})
}

// listUsers shows the users page, with the key root just issued to someone
// above the table, or why a change was refused in a toast, when one waits to
// be shown. Both are taken only once the table is read, so a failed read
// leaves them waiting for the next try.
func (s *site) listUsers(w http.ResponseWriter, r *http.Request) {
	// The first page is read straight away: it is the one usually asked for,
	// and its count places the pager for any other.
	users, total, err := s.users.List(r.Context(), 0, tablePageSize)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pg := newPager(r, usersTable, total)
	if pg.Offset() > 0 {
		if users, _, err = s.users.List(r.Context(), pg.Offset(), pg.Limit()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	p := usersPage{viewer: viewerOf(r.Context()), Users: users, Pager: pg, NewKey: s.takeUserKey(w, r)}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(usersPath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
		p.AddName = re.refill
	}
	s.showTables(w, r, http.StatusOK, p, usersTable)
}

// addUser creates a user and sends root back to the users page to see their
// key.
func (s *site) addUser(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("username"))
	user, key, err := s.users.Add(r.Context(), s.actorOf(r), name)
	if err != nil {
		s.refuseUserChange(w, r, err, name)
		return
	}
	s.showNewUserKey(w, r, user.Name, key)
}

// showNewUserKey sends root to the users page to see key, given to name.
func (s *site) showNewUserKey(w http.ResponseWriter, r *http.Request, name, key string) {
	who, _ := userFrom(r.Context())
	s.redirectToKey(w, r, who.session.ID, keyPage{newKey: newKey{Owner: name, Key: key}})
}

func (s *site) renameUser(w http.ResponseWriter, r *http.Request) {
	id, ok := s.userID(w, r)
	if !ok || !s.parseForm(w, r) {
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if err := s.users.Rename(
		r.Context(), s.actorOf(r), id, strings.TrimSpace(r.PostFormValue("username")), version,
	); err != nil {
		s.refuseUserChange(w, r, err, "")
		return
	}
	http.Redirect(w, r, usersReturn(r).String(), http.StatusSeeOther)
}

func (s *site) deactivateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := s.userID(w, r)
	if !ok || !s.parseForm(w, r) {
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	if err := s.users.Deactivate(r.Context(), s.actorOf(r), id, version); err != nil {
		s.refuseUserChange(w, r, err, "")
		return
	}
	http.Redirect(w, r, usersReturn(r).String(), http.StatusSeeOther)
}

func (s *site) reactivateUser(w http.ResponseWriter, r *http.Request) {
	s.issueUserKey(w, r, s.users.Reactivate)
}

func (s *site) newUserKey(w http.ResponseWriter, r *http.Request) {
	s.issueUserKey(w, r, s.users.IssueKey)
}

// issueUserKey gives the user in the path a new key with issue and has it
// shown, as addUser does. The user is read first, for the name on the key
// card: reading after would risk failing once the key is already replaced.
func (s *site) issueUserKey(
	w http.ResponseWriter,
	r *http.Request,
	issue func(ctx context.Context, who audit.Actor, id, version int64) (string, error),
) {
	id, ok := s.userID(w, r)
	if !ok || !s.parseForm(w, r) {
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	user, err := s.users.Get(r.Context(), id)
	if err != nil {
		s.refuseUserChange(w, r, err, "")
		return
	}
	key, err := issue(r.Context(), s.actorOf(r), id, version)
	if err != nil {
		s.refuseUserChange(w, r, err, "")
		return
	}
	s.showNewUserKey(w, r, user.Name, key)
}

// userID reads the user ID in the path, answering 404 for one that cannot
// name a user.
func (s *site) userID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return s.pathID(w, r, "id")
}

// pathID reads the ID in the path segment name, answering 404 for one that
// cannot name a row.
func (s *site) pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id < 1 {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}

// refuseUserChange answers a change auth refused, or the error page for a
// user that does not exist. A refusal redirects to the users page, at the
// page of the table the change was made on, as a success does, so a reload
// never sends the form again; the page then says why once. addName refills
// the add form after a refused add.
func (s *site) refuseUserChange(w http.ResponseWriter, r *http.Request, err error, addName string) {
	var message string
	switch {
	case errors.Is(err, auth.ErrNoUser):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, auth.ErrStale):
		message = userStale
	case errors.Is(err, auth.ErrInvalidUsername):
		message = invalidUsername
	case errors.Is(err, auth.ErrNameTaken):
		message = "That username is taken."
	case errors.Is(err, auth.ErrIsRoot):
		message = "Root cannot be changed here. Its key is replaced from its Account page."
	case errors.Is(err, auth.ErrActive):
		message = "That user is already active."
	case errors.Is(err, auth.ErrDeactivated):
		message = "That user is deactivated. Reactivate them to give them a new key."
	default:
		s.fail(w, r, err)
		return
	}
	s.refuse(w, r, usersReturn(r), message, addName, nil)
}

// refuse redirects to the page at to, which then says message once in a
// toast and refills its form with refill and picks, the choices of its
// selects. A refill too long to have been typed into the form is not kept;
// picks must hold only choices the form offers.
func (s *site) refuse(w http.ResponseWriter, r *http.Request, to *url.URL, message, refill string, picks map[string]string) {
	if len(refill) > maxRefilledName {
		refill = ""
	}
	s.holdRefusal(w, r, to, refusal{message: message, refill: refill, picks: picks})
}

// refuseNamingTimes is refuse for a message whose parts may name times, with
// no form to refill.
func (s *site) refuseNamingTimes(w http.ResponseWriter, r *http.Request, to *url.URL, parts []messagePart) {
	s.holdRefusal(w, r, to, refusal{parts: parts})
}

// holdRefusal keeps re for the page at to, which says it once, and
// redirects there.
func (s *site) holdRefusal(w http.ResponseWriter, r *http.Request, to *url.URL, re refusal) {
	re.page = to.Path
	who, _ := userFrom(r.Context())
	if s.refusals.hold(w, who.session.ID, re) {
		s.log.WarnContext(r.Context(), "too many refusals waiting to be shown: dropped the oldest")
	}
	http.Redirect(w, r, to.String(), http.StatusSeeOther)
}

// usersReturn is the users page a change answers with: the page of the
// table its form was on, which the form sends in its users.page field. Only
// a whole number above 1 is kept, rebuilt here, so the answer is always the
// users page itself and never an address the request chose.
func usersReturn(r *http.Request) *url.URL {
	return tableReturn(r, usersPath, usersTable)
}

// tableReturn is the page at path showing the page of table that r's form
// was on, which the form sends in its <table>.page field. Only a whole
// number above 1 is kept, rebuilt here, so the answer never goes to an
// address the request chose.
func tableReturn(r *http.Request, path, table string) *url.URL {
	u := &url.URL{Path: path}
	param := pageParam(table)
	if n, err := strconv.Atoi(r.PostFormValue(param)); err == nil && n > 1 {
		u.RawQuery = url.Values{param: {strconv.Itoa(n)}}.Encode()
	}
	return u
}
