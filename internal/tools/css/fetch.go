package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The pinned toolchain. Bumping a version means replacing its checksums too; a
// rebuild must give the same output months from now, so nothing is "latest".
const (
	tailwindVersion = "v4.3.3"
	tailwindURL     = "https://github.com/tailwindlabs/tailwindcss/releases/download/" + tailwindVersion + "/"

	daisyURL = "https://registry.npmjs.org/daisyui/-/daisyui-5.7.46.tgz"
	// SHA-256 of the tarball as downloaded. Its SHA-1 and SHA-512 match the
	// registry's shasum and dist.integrity at https://registry.npmjs.org/daisyui/5.7.46.
	daisySHA256 = "bc7ec4d7d4a30daebd1f11bbb25f7a96527f818d473aead7679201b34c77590c"
	daisyDir    = "daisyui"
	// Written into daisyDir once extracted, so a later run trusts the tree
	// without the tarball, and refetches when the pin changes.
	daisyMarker = ".verified-sha256"
)

// Limits on what a download or the extracted package may take on disk. The
// largest Tailwind binary is about 110 MB and daisyUI about 2 MB unpacked.
const (
	maxDownload  = 256 << 20
	maxExtracted = 64 << 20
)

// asset is one platform's Tailwind binary.
type asset struct {
	name   string
	sha256 string
}

// tailwindAssets holds the release's checksums by GOOS/GOARCH. Each matches both
// the release's sha256sums.txt and the digest GitHub's API reports for the asset
// (api.github.com/repos/tailwindlabs/tailwindcss/releases/tags/v4.3.3). The
// glibc Linux builds are used: CI and the usual distributions have glibc.
var tailwindAssets = map[string]asset{
	"windows/amd64": {"tailwindcss-windows-x64.exe", "e0e260ce048014e9268f6237ff18f8ccf02cef521cbd0ae04e82c2cdf7aa3955"},
	"linux/amd64":   {"tailwindcss-linux-x64", "dc61b3ac6b8c9ca874c0cc4c57b2409791a64c5540404ca5f5367360babc313a"},
	"linux/arm64":   {"tailwindcss-linux-arm64", "55fd0b241214eff3de1e8ee4f22796662f2d2e7a49bcfca7477cfd0bac398195"},
	"darwin/arm64":  {"tailwindcss-macos-arm64", "cdf646702987a743464dff4d9c60fd4480d1c1e73dd819a9a67f1078815dce9d"},
	"darwin/amd64":  {"tailwindcss-macos-x64", "7922e0953f2110c05976e3bf58f14e643d90427575e766b7d433f5f80cbee7e1"},
}

// Limits on a download's waits. A slow link is fine and the whole download has
// no limit; a link that stops sending is not, so a stalled download fails after
// idleTimeout without a byte rather than hanging the run.
const (
	connectTimeout = 30 * time.Second
	headerTimeout  = 30 * time.Second
	idleTimeout    = 60 * time.Second
)

var (
	errChecksum = errors.New("checksum mismatch")
	errStalled  = errors.New("stalled")
)

func tailwindFor(goos, goarch string) (asset, error) {
	a, ok := tailwindAssets[goos+"/"+goarch]
	if !ok {
		return asset{}, fmt.Errorf("no pinned Tailwind %s binary for %s/%s", tailwindVersion, goos, goarch)
	}
	return a, nil
}

type toolchain struct {
	dir    string
	out    io.Writer
	client *http.Client
	// idle is how long a download may go without receiving a byte.
	idle time.Duration
}

func newToolchain(dir string, out io.Writer) toolchain {
	// GitHub redirects release downloads to its storage host; following that is
	// expected, a downgrade to plain http is not.
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: connectTimeout}).DialContext,
		TLSHandshakeTimeout:   connectTimeout,
		ResponseHeaderTimeout: headerTimeout,
		ForceAttemptHTTP2:     true,
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return fmt.Errorf("redirect to %s refused: not https", req.URL)
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	}}
	return toolchain{dir: dir, out: out, client: client, idle: idleTimeout}
}

// fetch makes sure the verified toolchain is in place and returns the Tailwind
// binary's path. What is already there and verified is kept.
func (t toolchain) fetch(ctx context.Context) (string, error) {
	tw, err := tailwindFor(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(t.dir, 0o755); err != nil {
		return "", err
	}

	bin := filepath.Join(t.dir, "tailwindcss")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	ok, err := hasSHA256(bin, tw.sha256)
	if err != nil {
		return "", err
	}
	if !ok {
		if err := t.installTailwind(ctx, tw, bin); err != nil {
			return "", err
		}
	}

	daisy := filepath.Join(t.dir, daisyDir)
	marker, err := os.ReadFile(filepath.Join(daisy, daisyMarker))
	if err != nil || strings.TrimSpace(string(marker)) != daisySHA256 {
		if err := t.installDaisy(ctx, daisy); err != nil {
			return "", err
		}
	}
	fmt.Fprintln(t.out, "toolchain ready in", t.dir)
	return bin, nil
}

func (t toolchain) installTailwind(ctx context.Context, tw asset, bin string) error {
	tmp, err := t.download(ctx, tailwindURL+tw.name, tw.name, tw.sha256)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, bin)
}

// installDaisy extracts into a fresh directory beside the old one and swaps it
// in only when complete, so an interrupted run never leaves a partial package.
func (t toolchain) installDaisy(ctx context.Context, dst string) error {
	archive, err := t.download(ctx, daisyURL, path.Base(daisyURL), daisySHA256)
	if err != nil {
		return err
	}
	defer os.Remove(archive)

	tmp, err := os.MkdirTemp(t.dir, daisyDir+"-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := extract(f, tmp); err != nil {
		return fmt.Errorf("extract %s: %w", path.Base(daisyURL), err)
	}
	if err := os.WriteFile(filepath.Join(tmp, daisyMarker), []byte(daisySHA256+"\n"), 0o644); err != nil {
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	fmt.Fprintln(t.out, "extracted daisyUI to", dst)
	return nil
}

// download fetches url into a new file in the toolchain directory and returns
// its path only once its SHA-256 is want.
//
// The idle timer runs from the request on, so it also covers a connection that
// never answers, and every byte received rearms it.
func (t toolchain) download(ctx context.Context, url, name, want string) (string, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(t.idle, func() {
		cancel(fmt.Errorf("%w: nothing received for %v", errStalled, t.idle))
	})
	defer stall.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(t.out, "downloading", url)
	resp, err := t.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", name, stalledCause(ctx, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: %s", name, resp.Status)
	}
	p := &progress{out: t.out, name: name, total: resp.ContentLength}
	body := idleReader{r: resp.Body, timer: stall, idle: t.idle}
	file, err := saveVerified(t.dir, io.TeeReader(body, p), want, maxDownload)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", name, stalledCause(ctx, err))
	}
	fmt.Fprintf(t.out, "%s: done, %s, checksum verified\n", name, mib(p.done))
	return file, nil
}

// stalledCause names the stall when that is why err happened: the transport
// reports only that the request's context was cancelled.
func stalledCause(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); errors.Is(cause, errStalled) {
		return cause
	}
	return err
}

// idleReader rearms timer each time a read brings bytes.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (r idleReader) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	if n > 0 {
		r.timer.Reset(r.idle)
	}
	return n, err
}

// saveVerified writes r to a new file in dir and returns its path if its
// SHA-256 is want. On any failure the file is removed: nothing unverified stays.
func saveVerified(dir string, r io.Reader, want string, limit int64) (_ string, err error) {
	f, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()

	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", fmt.Errorf("larger than the %s limit", mib(limit))
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != want {
		return "", fmt.Errorf("%w: got sha256 %s, want %s", errChecksum, got, want)
	}
	return f.Name(), nil
}

// hasSHA256 reports whether the file at name exists with the given checksum.
func hasSHA256(name, want string) (bool, error) {
	f, err := os.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return false, err
	}
	return hex.EncodeToString(hash.Sum(nil)) == want, nil
}

// extract unpacks an npm tarball into dir, dropping the package/ prefix all its
// entries carry. Only plain files and directories are accepted, every path must
// stay inside dir, and writes go through os.Root so none can leave it anyway.
func extract(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	tr := tar.NewReader(gz)
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name, err := entryPath(hdr.Name)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			total += hdr.Size
			if hdr.Size < 0 || total > maxExtracted {
				return fmt.Errorf("unpacks to more than %s", mib(maxExtracted))
			}
			if err := writeEntry(root, name, tr, hdr.Size); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%q: entry type %q not allowed", hdr.Name, hdr.Typeflag)
		}
	}
}

// entryPath turns a tar entry name into a local path under the package root,
// or "" for the root itself.
func entryPath(name string) (string, error) {
	rest, ok := strings.CutPrefix(name, "package/")
	if !ok && name != "package" {
		return "", fmt.Errorf("%q: outside package/", name)
	}
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" {
		return "", nil
	}
	// A backslash is a separator on Windows only; refusing it everywhere makes
	// the check the same on every platform.
	if strings.Contains(rest, `\`) || !filepath.IsLocal(filepath.FromSlash(rest)) {
		return "", fmt.Errorf("%q: path escapes the package", name)
	}
	return filepath.FromSlash(rest), nil
}

func writeEntry(root *os.Root, name string, r io.Reader, size int64) (err error) {
	if parent := filepath.Dir(name); parent != "." {
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.CopyN(f, r, size)
	return err
}

// progress reports a download every tenth of the way (every 8 MiB when the
// size isn't known), and at least every progressEvery, so a slow link still
// shows it is moving.
type progress struct {
	out   io.Writer
	name  string
	total int64
	done  int64
	next  int64
	last  time.Time
}

const progressEvery = 15 * time.Second

func (p *progress) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	step := int64(8 << 20)
	if p.total > 0 {
		step = max(p.total/10, 1)
	}
	if p.done >= p.next || time.Since(p.last) >= progressEvery {
		if p.total > 0 {
			fmt.Fprintf(p.out, "%s: %s / %s\n", p.name, mib(p.done), mib(p.total))
		} else {
			fmt.Fprintf(p.out, "%s: %s\n", p.name, mib(p.done))
		}
		p.next = (p.done/step + 1) * step
		p.last = time.Now()
	}
	return len(b), nil
}

func mib(n int64) string {
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}
