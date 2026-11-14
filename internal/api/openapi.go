package api

import (
	_ "embed"
	"net/http"
)

// openAPIDocument describes the API. It is written by hand, and a test fails
// if it and the registered routes disagree.
//
//go:embed openapi.json
var openAPIDocument []byte

// serveOpenAPI answers without a token: the document holds no data.
func serveOpenAPI(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "application/json")
	// A failed write means the client has gone, so there is nobody to tell.
	_, _ = w.Write(openAPIDocument)
	return nil
}
