package api

import (
	"net/http"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/clientip"
)

// actorOf is who the authenticated request r acts as, for the audit: the
// token's owner through the token, with its label as it is now. The address
// is the one a throttle would count the request against, empty when it can't
// be read; it is only stored, never logged.
func (a *api) actorOf(r *http.Request) audit.Actor {
	c := callerFrom(r.Context())
	addr, _ := clientip.Resolve(r, a.o.TrustedProxies)
	address := ""
	if addr.IsValid() {
		address = clientip.Key(addr)
	}
	return audit.Actor{
		UserID:     c.user.ID,
		Via:        audit.ViaToken,
		TokenID:    &c.token.ID,
		TokenLabel: c.token.Label,
		Address:    address,
	}
}
