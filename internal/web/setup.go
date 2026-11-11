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
		s.show(w, r, http.StatusBadRequest, setupPage{Username: name, Error: "A username is 1 to 32 letters, digits, dots, underscores or hyphens."})
		return
	}

	client := s.clientKey(r)
	if wait, ok := s.limiter.Allow(setupAccount, client); !ok {
		setRetryAfter(w, wait)
		s.show(w, r, http.StatusTooManyRequests, setupPage{Username: name, Error: tooManyAttempts})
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
		s.limiter.Failure(setupAccount, client)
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

	// The key is shown even if signing in fails, since it can't be shown
	// again; Continue then leads to the sign-in page instead.
	next := "/"
	if err := s.startSession(w, r, user); err != nil {
		s.log.ErrorContext(r.Context(), "sign in after setup", "error", err)
		next = "/sign-in"
	}
	s.show(w, r, http.StatusOK, keyPage{Username: user.Name, Key: key, Next: next})
}
