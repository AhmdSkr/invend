package web

import (
	"net/http"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/clientip"
)

// actorOf is who the signed-in request r acts as, for the audit. The address
// is the one the throttle counts the request against, empty when it can't be
// read; it is only stored, never logged.
func (s *site) actorOf(r *http.Request) audit.Actor {
	who, _ := userFrom(r.Context())
	return audit.Actor{
		UserID:    who.user.ID,
		Via:       audit.ViaSession,
		SessionID: &who.session.ID,
		Address:   s.addressOf(r),
	}
}

// addressOf is the address the throttle counts r against, empty when it
// can't be read.
func (s *site) addressOf(r *http.Request) string {
	addr, _ := clientip.Resolve(r, s.trusted)
	if !addr.IsValid() {
		return ""
	}
	return clientip.Key(addr)
}
