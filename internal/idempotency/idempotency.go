// Package idempotency makes a create safe to send twice. It keeps each key
// beside the create, in the caller's transaction, so the domain code holds no
// key logic.
package idempotency

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
)

var (
	//go:embed queries/find.sql
	findSQL string
	//go:embed queries/insert.sql
	insertSQL string
)

const (
	maxKeyLen = 64
	hashLen   = 32
)

var (
	// ErrBadKey means the key is not 1 to 64 visible ASCII characters.
	ErrBadKey = errors.New("the idempotency key must be 1 to 64 visible ASCII characters")
	// ErrKeyReused means the key was used before for another request.
	ErrKeyReused = errors.New("the idempotency key was used for a different request")
)

// CheckKey returns ErrBadKey unless key is 1 to 64 characters from ! to ~.
func CheckKey(key string) error {
	if len(key) < 1 || len(key) > maxKeyLen {
		return ErrBadKey
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return ErrBadKey
		}
	}
	return nil
}

// Do runs create once for the user's key and answers the same ID if the key
// comes again with the same hash and resource. The key is kept in tx, so it
// lives or dies with what create wrote; Do never commits or rolls back, and
// the caller rolls back on any error. The caller must hold the write lock
// from the start of tx, so two requests with one key cannot both reach create.
//
// An empty key means no key: create runs and nothing is kept. Otherwise a bad
// key is ErrBadKey, and a key seen before with another hash or resource is
// ErrKeyReused with nothing written. replayed is true when the ID is the
// stored one and create did not run. hash is the 32 bytes from Hash.Sum and
// resource names the kind of thing created.
func Do(ctx context.Context, tx *sql.Tx, userID int64, key, resource string, hash []byte, create func() (int64, error)) (resourceID int64, replayed bool, err error) {
	if key == "" {
		id, err := create()
		return id, false, err
	}
	if err := CheckKey(key); err != nil {
		return 0, false, err
	}
	if len(hash) != hashLen {
		return 0, false, fmt.Errorf("idempotency: request hash is %d bytes, want %d", len(hash), hashLen)
	}
	if resource == "" {
		return 0, false, errors.New("idempotency: resource is empty")
	}

	var storedHash []byte
	var storedResource string
	var storedID int64
	err = tx.QueryRowContext(ctx, findSQL, userID, key).Scan(&storedHash, &storedResource, &storedID)
	switch {
	case err == nil:
		if !bytes.Equal(storedHash, hash) || storedResource != resource {
			return 0, false, ErrKeyReused
		}
		return storedID, true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return 0, false, fmt.Errorf("find idempotency key: %w", err)
	}

	id, err := create()
	if err != nil {
		return 0, false, err
	}
	if _, err := tx.ExecContext(ctx, insertSQL, userID, key, hash, resource, id); err != nil {
		return 0, false, fmt.Errorf("keep idempotency key: %w", err)
	}
	return id, false, nil
}
