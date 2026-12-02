package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed templates
var embeddedTemplates embed.FS

// renderer holds every page's template, each parsed once together with the
// shared shells under templates/shell.
type renderer struct {
	pages map[string]*template.Template
}

// newRenderer parses every template in fsys, so a broken one stops the
// program at start rather than failing a request later.
func newRenderer(fsys fs.FS, static *staticFiles) (*renderer, error) {
	funcs := template.FuncMap{
		"asset":   static.url,
		"when":    when,
		"rfc3339": func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
		// The whole date and time, for a title over a shorter time.
		"fullWhen": func(t time.Time) string { return t.UTC().Format("Monday 2 January 2006, 15:04") + " UTC" },
		"year":     func() int { return time.Now().Year() },
		// A purchase's number, as people see it.
		"purchaseNumber": purchaseNumber,
		// A sale's number, as people see it.
		"saleNumber": saleNumber,
	}
	shells, err := template.New("").Funcs(funcs).ParseFS(fsys, "templates/shell/*.html")
	if err != nil {
		return nil, fmt.Errorf("templates: %w", err)
	}
	files, err := fs.Glob(fsys, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("templates: %w", err)
	}
	r := &renderer{pages: make(map[string]*template.Template, len(files))}
	for _, file := range files {
		t, err := shells.Clone()
		if err == nil {
			t, err = t.ParseFS(fsys, file)
		}
		if err != nil {
			return nil, fmt.Errorf("templates: %w", err)
		}
		if t.Lookup("page") == nil {
			return nil, fmt.Errorf("templates: %s defines no \"page\"", file)
		}
		r.pages[strings.TrimSuffix(path.Base(file), ".html")] = t
	}
	return r, nil
}

// when is a time as the pages show it, in UTC and saying so: without script
// the browser cannot turn it into the reader's zone, and an unlabelled time
// would mislead.
func when(t time.Time) string { return t.UTC().Format("2 Jan 2006, 15:04") + " UTC" }

// render writes p with status. The page is rendered into a buffer first, so a
// template error sends a plain 500 rather than half a page. The error is
// returned for the caller to log.
func (r *renderer) render(w http.ResponseWriter, status int, p page) error {
	return r.execute(w, status, p, "page")
}

// renderTables writes p, or only the container of one of its paged tables
// when req is htmx asking for that container: the pager's links swap just
// their own table. Both answers depend on htmx's headers, so both say so.
func (r *renderer) renderTables(w http.ResponseWriter, req *http.Request, status int, p page, tables ...string) error {
	h := w.Header()
	h.Add("Vary", "HX-Request")
	h.Add("Vary", "HX-Target")
	for _, table := range tables {
		if wantsTable(req, table) {
			return r.execute(w, status, p, tableID(table))
		}
	}
	return r.execute(w, status, p, "page")
}

// execute writes the template called name from p's page.
func (r *renderer) execute(w http.ResponseWriter, status int, p page, name string) error {
	t, ok := r.pages[p.templateName()]
	if !ok {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return fmt.Errorf("render: no template %q", p.templateName())
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, p); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return fmt.Errorf("render %s: %w", p.templateName(), err)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// Pages are per user and one of them carries a fresh key, so none may be
	// kept by a browser or proxy.
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	// A failed write means the client has gone; there is nobody to tell.
	_, _ = buf.WriteTo(w)
	return nil
}
