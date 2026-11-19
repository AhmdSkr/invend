package web

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/server"
)

// setupAccount is the name setup code attempts are throttled under. It can't
// clash with a real account: usernames have no spaces.
const setupAccount = "setup code"

// setupState holds the first-run setup code, in memory only. done is read on
// every request, so it is atomic; the code is guarded by mu so two correct
// submissions can't both use it.
type setupState struct {
	done atomic.Bool
	mu   sync.Mutex
	code string // "" once root exists, which matches nothing
}

func newSetupState(rootExists bool) *setupState {
	st := &setupState{}
	if rootExists {
		st.done.Store(true)
	} else {
		st.code = auth.NewSetupCode()
	}
	return st
}

// finish marks setup done and forgets the code, so it stops working.
func (st *setupState) finish() {
	st.code = ""
	st.done.Store(true)
}

// Once root exists, /setup leads home: it creates nothing, and an old
// bookmark to it still lands somewhere useful.
func (s *site) setupForm(w http.ResponseWriter, r *http.Request) {
	if s.setup.done.Load() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.show(w, r, http.StatusOK, setupPage{})
}

func (s *site) setupSubmit(w http.ResponseWriter, r *http.Request) {
	if s.setup.done.Load() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("username"))
	// The username and the currency are checked first: they are no secret,
	// so a slip in either shouldn't count as a guess at the code.
	cur, curErr := currency.Lookup(r.PostFormValue("currency"))
	refill := setupPage{Username: name, Currency: cur.Code}
	if err := auth.CheckUsername(name); err != nil {
		refill.Error = invalidUsername
		s.show(w, r, http.StatusBadRequest, refill)
		return
	}
	if curErr != nil {
		refill.Error = "Choose the currency prices are in."
		s.show(w, r, http.StatusBadRequest, refill)
		return
	}

	client := s.clientKey(r)
	if wait, ok := s.limiter.Allow(setupAccount, client); !ok {
		secs := setRetryAfter(w, wait)
		refill.Error = tooManyAttemptsFor(secs)
		s.show(w, r, http.StatusTooManyRequests, refill)
		return
	}

	st := s.setup
	st.mu.Lock()
	defer st.mu.Unlock()
	if !auth.SetupCodeMatches(st.code, r.PostFormValue("code")) {
		// A second submission that lost the race to a correct one lands
		// here too, with the code already cleared.
		if st.done.Load() {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		refill.Error = "Wrong setup code."
		s.show(w, r, http.StatusUnauthorized, refill)
		return
	}

	made, err := s.users.RunSetup(r.Context(), auth.Setup{
		Name:         name,
		Device:       auth.DeviceName(r.UserAgent()),
		Address:      s.addressOf(r),
		CurrencyCode: cur.Code,
	})
	if errors.Is(err, auth.ErrRootExists) {
		st.finish()
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st.finish()
	s.limiter.Success(setupAccount, client)
	s.log.InfoContext(r.Context(), "root account created", "user_id", made.User.ID)
	server.LogUser(r.Context(), made.User.ID)
	setSessionCookie(w, made.Token)
	s.redirectToKey(w, r, made.Session.ID, keyPage{
		newKey: newKey{Owner: made.User.Name, Key: made.Key, IsOwn: true},
		Next:   "/",
	})
}
