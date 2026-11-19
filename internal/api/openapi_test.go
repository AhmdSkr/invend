package api

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
)

// openAPIDoc is the part of the document the tests read.
type openAPIDoc struct {
	OpenAPI string `json:"openapi"`
	Info    struct {
		Description string `json:"description"`
	} `json:"info"`
	Servers []struct {
		URL string `json:"url"`
	} `json:"servers"`
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		SecuritySchemes map[string]struct {
			Type        string `json:"type"`
			Scheme      string `json:"scheme"`
			Description string `json:"description"`
		} `json:"securitySchemes"`
	} `json:"components"`
}

// httpMethods are the keys of a path item that name operations.
var httpMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

func readOpenAPI(t *testing.T) openAPIDoc {
	t.Helper()
	var doc openAPIDoc
	if err := json.Unmarshal(openAPIDocument, &doc); err != nil {
		t.Fatalf("the document is not JSON: %v", err)
	}
	return doc
}

func TestOpenAPIDocumentNamesExactlyTheRegisteredRoutes(t *testing.T) {
	doc := readOpenAPI(t)
	if len(doc.Servers) != 1 || doc.Servers[0].URL != "/api/v1" {
		t.Fatalf("servers = %+v, want the one /api/v1", doc.Servers)
	}

	// documented maps each operation to whether it says "security": [],
	// which is what makes it public.
	documented := map[string]bool{}
	for path, operations := range doc.Paths {
		for method, raw := range operations {
			if !slices.Contains(httpMethods, method) {
				continue
			}
			var op struct {
				Security *[]json.RawMessage `json:"security"`
			}
			if err := json.Unmarshal(raw, &op); err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			documented[strings.ToUpper(method)+" /api/v1"+path] = op.Security != nil && len(*op.Security) == 0
		}
	}
	registered := newAPI(Options{}).routes

	for _, pattern := range slices.Sorted(maps.Keys(registered)) {
		public, ok := documented[pattern]
		if !ok {
			t.Errorf("route %s is missing from the document", pattern)
			continue
		}
		if public != registered[pattern].isPublic {
			t.Errorf("route %s: the document says public = %v, the route %v", pattern, public, registered[pattern].isPublic)
		}
	}
	for _, pattern := range slices.Sorted(maps.Keys(documented)) {
		if _, ok := registered[pattern]; !ok {
			t.Errorf("the document names %s, which is not a route", pattern)
		}
	}
}

func TestOpenAPIDocumentSaysTokensGoOnlyOverHTTPS(t *testing.T) {
	doc := readOpenAPI(t)
	if !strings.HasPrefix(doc.OpenAPI, "3.1.") {
		t.Errorf("openapi = %q, want 3.1", doc.OpenAPI)
	}
	bearer, ok := doc.Components.SecuritySchemes["bearer"]
	if !ok || bearer.Type != "http" || bearer.Scheme != "bearer" {
		t.Fatalf("security schemes = %+v, want an http bearer scheme", doc.Components.SecuritySchemes)
	}
	for name, text := range map[string]string{"info": doc.Info.Description, "the scheme": bearer.Description} {
		if !strings.Contains(text, "MUST only be sent over HTTPS") {
			t.Errorf("%s does not say a token must only be sent over HTTPS", name)
		}
	}
}

func TestOpenAPIDocumentReferencesOnlyWhatItDefines(t *testing.T) {
	var doc any
	if err := json.Unmarshal(openAPIDocument, &doc); err != nil {
		t.Fatal(err)
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok && !resolves(doc, ref) {
				t.Errorf("$ref %q leads nowhere", ref)
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(doc)
}

// resolves reports whether ref, a local JSON pointer, names something in doc.
func resolves(doc any, ref string) bool {
	path, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return false
	}
	node := doc
	for _, key := range strings.Split(path, "/") {
		m, ok := node.(map[string]any)
		if !ok {
			return false
		}
		if node, ok = m[key]; !ok {
			return false
		}
	}
	return true
}

func TestOpenAPIDocumentIsServedWithoutAToken(t *testing.T) {
	f := newFixture(t)

	rec := f.get("/api/v1/openapi.json", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), openAPIDocument) {
		t.Error("the body is not the embedded document")
	}
}

func TestOpenAPIDocumentListsEveryAuditResource(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name   string `json:"name"`
				Schema struct {
					Enum []string `json:"enum"`
				} `json:"schema"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(openAPIDocument, &doc); err != nil {
		t.Fatal(err)
	}
	var enum []string
	for _, p := range doc.Paths["/audit"]["get"].Parameters {
		if p.Name == "resource" {
			enum = p.Schema.Enum
		}
	}
	if got, want := slices.Sorted(slices.Values(enum)), audit.Resources(); !slices.Equal(got, want) {
		t.Errorf("resource enum = %v, want %v", got, want)
	}
}
