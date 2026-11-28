// Package catalog stores what Invend sells: items, with their tags and
// listed prices, and the deployment's currency those prices are in.
package catalog

import "errors"

// ErrStale means what the caller read has changed since, so the write was
// refused and nothing changed.
var ErrStale = errors.New("this changed since it was loaded; reload and try again")
