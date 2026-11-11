package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTailwindFor(t *testing.T) {
	tests := []struct {
		platform string
		want     string
	}{
		{"windows/amd64", "tailwindcss-windows-x64.exe"},
		{"linux/amd64", "tailwindcss-linux-x64"},
		{"linux/arm64", "tailwindcss-linux-arm64"},
		{"darwin/arm64", "tailwindcss-macos-arm64"},
		{"darwin/amd64", "tailwindcss-macos-x64"},
		{"windows/arm64", ""},
		{"linux/386", ""},
	}
	for _, tt := range tests {
		t.Run(tt.platform, func(t *testing.T) {
			goos, goarch, _ := strings.Cut(tt.platform, "/")
			got, err := tailwindFor(goos, goarch)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("got %q, want an error", got.name)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.name != tt.want || len(got.sha256) != 64 {
				t.Errorf("got %+v, want %s with a SHA-256", got, tt.want)
			}
		})
	}
}

func TestToolchain_Download(t *testing.T) {
	const chunks = 15
	chunk := []byte("toolchain bytes ")
	data := bytes.Repeat(chunk, chunks)
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	const idle = 200 * time.Millisecond

	tests := []struct {
		name string
		// serve answers the request; it must return once stop is closed.
		serve   func(w http.ResponseWriter, stop <-chan struct{})
		wantErr error
	}{
		{
			// The gaps add up to more than idle, so only an idle limit lets it
			// finish: one on the whole download would cut it off.
			name: "a slow but steady download finishes",
			serve: func(w http.ResponseWriter, stop <-chan struct{}) {
				for range chunks {
					w.Write(chunk)
					w.(http.Flusher).Flush()
					time.Sleep(idle / 10)
				}
			},
		},
		{
			name: "no answer to the request",
			serve: func(w http.ResponseWriter, stop <-chan struct{}) {
				<-stop
			},
			wantErr: errStalled,
		},
		{
			name: "the body stops partway",
			serve: func(w http.ResponseWriter, stop <-chan struct{}) {
				w.Write(chunk)
				w.(http.Flusher).Flush()
				<-stop
			},
			wantErr: errStalled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			release := make(chan struct{})
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				stop := make(chan struct{})
				go func() {
					select {
					case <-r.Context().Done():
					case <-release:
					}
					close(stop)
				}()
				tt.serve(w, stop)
			}))
			// Cleanups run last first: the handlers are released, then the
			// server waits for them.
			t.Cleanup(ts.Close)
			t.Cleanup(func() { close(release) })

			dir := t.TempDir()
			tc := newToolchain(dir, io.Discard)
			tc.idle = idle

			start := time.Now()
			got, err := tc.download(t.Context(), ts.URL, "tool", want)

			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("download() = %v", err)
				}
				if saved, _ := os.ReadFile(got); !bytes.Equal(saved, data) {
					t.Errorf("saved %q, want %q", saved, data)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("download() = %v, want %v", err, tt.wantErr)
			}
			if took := time.Since(start); took > 10*idle {
				t.Errorf("a stall took %v to fail, want about %v", took, idle)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("left %d files behind after a stalled download", len(left))
			}
		})
	}
}

func TestSaveVerified(t *testing.T) {
	data := []byte("toolchain bytes")
	sum := sha256.Sum256(data)
	good := hex.EncodeToString(sum[:])

	tests := []struct {
		name    string
		want    string
		limit   int64
		fails   bool
		wantErr error
	}{
		{name: "matching checksum", want: good, limit: 1 << 10},
		{name: "mismatched checksum", want: strings.Repeat("0", 64), limit: 1 << 10, fails: true, wantErr: errChecksum},
		{name: "over the size limit", want: good, limit: 4, fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			got, err := saveVerified(dir, bytes.NewReader(data), tt.want, tt.limit)
			if !tt.fails {
				if err != nil {
					t.Fatal(err)
				}
				if saved, _ := os.ReadFile(got); !bytes.Equal(saved, data) {
					t.Errorf("saved %q, want %q", saved, data)
				}
				return
			}
			if err == nil {
				t.Fatal("no error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("error %v, want %v", err, tt.wantErr)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("left %d files behind after a failed download", len(left))
			}
		})
	}
}

type entry struct {
	name     string
	typeflag byte
	body     string
	link     string
}

func tarball(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: 0o644, Linkname: e.link}
		if e.typeflag == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtract(t *testing.T) {
	archive := tarball(t,
		entry{name: "package/", typeflag: tar.TypeDir},
		entry{name: "package/index.js", typeflag: tar.TypeReg, body: "export {}"},
		entry{name: "package/theme/light.css", typeflag: tar.TypeReg, body: ":root{}"},
	)
	dir := t.TempDir()
	if err := extract(bytes.NewReader(archive), dir); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"index.js": "export {}", "theme/light.css": ":root{}"} {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestExtract_Rejects(t *testing.T) {
	tests := []struct {
		name  string
		entry entry
	}{
		{"parent traversal", entry{name: "package/../evil.js", typeflag: tar.TypeReg, body: "x"}},
		{"deep traversal", entry{name: "package/a/../../../evil.js", typeflag: tar.TypeReg, body: "x"}},
		{"absolute path", entry{name: "/etc/evil.js", typeflag: tar.TypeReg, body: "x"}},
		{"absolute after prefix", entry{name: "package//etc/evil.js", typeflag: tar.TypeReg, body: "x"}},
		{"backslash traversal", entry{name: `package/a\..\..\evil.js`, typeflag: tar.TypeReg, body: "x"}},
		{"outside package", entry{name: "other/evil.js", typeflag: tar.TypeReg, body: "x"}},
		{"symlink", entry{name: "package/link", typeflag: tar.TypeSymlink, link: "../../evil"}},
		{"hardlink", entry{name: "package/link", typeflag: tar.TypeLink, link: "/etc/passwd"}},
		{"device", entry{name: "package/dev", typeflag: tar.TypeChar}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The target sits one level down so anything escaping it lands in
			// parent, where the test can see it.
			parent := t.TempDir()
			dir := filepath.Join(parent, "pkg")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			archive := tarball(t, tt.entry)
			if err := extract(bytes.NewReader(archive), dir); err == nil {
				t.Fatal("extracted, want an error")
			}
			if left, _ := os.ReadDir(parent); len(left) != 1 {
				t.Errorf("%d entries beside the target, want none", len(left)-1)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Errorf("%d entries written into the target", len(left))
			}
		})
	}
}
