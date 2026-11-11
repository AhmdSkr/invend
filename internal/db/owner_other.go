//go:build !unix

package db

import "io/fs"

// chownLike does nothing: outside Unix, a new file's access comes from the
// directory it is in, as the old file's did.
func chownLike(string, fs.FileInfo) error { return nil }
