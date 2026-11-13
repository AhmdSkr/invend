package web

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/AhmdSkr/invend/internal/auth"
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
	// The username is checked first: it is no secret, so a typo in it
	// shouldn't count as a guess at the code.
	if err := auth.CheckUsername(name); err != nil {
		s.show(w, r, http.StatusBadRequest, setupPage{Username: name, Error: invalidUsername})
		return
	}

	client := s.clientKey(r)
	if wait, ok := s.limiter.Allow(setupAccount, client); !ok {
		secs := setRetryAfter(w, wait)
		s.show(w, r, http.StatusTooManyRequests, setupPage{Username: name, Error: tooManyAttemptsFor(secs)})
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
		s.show(w, r, http.StatusUnauthorized, setupPage{Username: name, Error: "Wrong setup code."})
		return
	}

	user, key, err := s.users.CreateRoot(r.Context(), name)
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
	s.log.InfoContext(r.Context(), "root account created", "user_id", user.ID)

	sess, err := s.startSession(w, r, user)
	if err != nil {
		// With no session to hold the key for, this answer is the only place
		// left to show it, so it is shown here rather than lost, in the
		// signed-out layout; Continue then leads to the sign-in page.
		s.log.ErrorContext(r.Context(), "sign in after setup", "error", err)
		s.show(w, r, http.StatusOK, keyPage{newKey: newKey{Owner: user.Name, Key: key, IsOwn: true}, Next: "/sign-in"})
		return
	}
	s.redirectToKey(w, r, sess.ID, keyPage{newKey: newKey{Owner: user.Name, Key: key, IsOwn: true}, Next: "/"})
}
