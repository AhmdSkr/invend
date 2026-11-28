package problem

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWrite(t *testing.T) {
	tests := []struct {
		name string
		p    *Problem
		want string
	}{
		{
			name: "no fields",
			p:    &Problem{Status: http.StatusNotFound, Detail: "There is nothing here."},
			want: `{"type":"about:blank","title":"Not Found","status":404,"detail":"There is nothing here."}`,
		},
		{
			name: "refused fields",
			p: &Problem{
				Status: http.StatusUnprocessableEntity, Detail: "Some fields are refused.",
				Fields: []Field{{Pointer: "/sku", Detail: "taken"}},
			},
			want: `{"type":"about:blank","title":"Unprocessable Entity","status":422,"detail":"Some fields are refused.",` +
				`"errors":[{"pointer":"/sku","detail":"taken"}]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Length", "99")
			rec.Header().Set("Content-Encoding", "gzip")
			Write(rec, tt.p)
			if rec.Code != tt.p.Status {
				t.Errorf("status = %d, want %d", rec.Code, tt.p.Status)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/problem+json" {
				t.Errorf("Content-Type = %q, want application/problem+json", got)
			}
			if rec.Header().Get("Content-Length") != "" || rec.Header().Get("Content-Encoding") != "" {
				t.Errorf("headers %v describe a body that was not sent", rec.Header())
			}
			if got := rec.Body.String(); got != tt.want {
				t.Errorf("body = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestErrorNamesStatusAndDetail(t *testing.T) {
	p := &Problem{Status: http.StatusConflict, Detail: "That SKU is taken."}
	if got, want := p.Error(), "409: That SKU is taken."; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}
