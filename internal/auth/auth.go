// Package auth keeps accounts, their keys and their sign-in sessions. Keys
// and session tokens are shown once and stored only as their SHA-256.
package auth

import "errors"

var (
	ErrInvalidUsername = errors.New("a username is 1 to 32 letters, digits, dots, underscores or hyphens")
	ErrRootExists      = errors.New("a root account already exists")
	ErrNoRoot          = errors.New("no root account exists")
	ErrNoUser          = errors.New("no such user")
	// ErrBadCredentials covers a wrong username and a wrong key alike, so an
	// answer never reveals which usernames exist.
	ErrBadCredentials = errors.New("wrong username or key")
	// ErrNoSession covers unknown, ended and expired sessions alike.
	ErrNoSession = errors.New("no such session")
)
