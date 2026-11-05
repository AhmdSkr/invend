package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const testName = "invend-image-check-test"

// fakeDocker stands in for the docker command. It behaves like a Docker where
// everything works, apart from the calls matched by failOn, or answered by
// answers, each keyed by a substring of the arguments.
type fakeDocker struct {
	mu       sync.Mutex
	calls    []string
	failOn   string
	answers  map[string]string
	removed  bool
	leftover string
	// onCall runs at the start of each call, so a test can act mid-run.
	onCall func(call string)
	// cancelledCleanup records a removal made with a context already over.
	cancelledCleanup bool
}

func (d *fakeDocker) handle(ctx context.Context, args []string) (string, error) {
	call := strings.Join(args, " ")
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, call)
	if d.onCall != nil {
		d.onCall(call)
	}

	if strings.HasPrefix(call, "rm ") || strings.HasPrefix(call, "volume rm ") || strings.HasPrefix(call, "image rm ") {
		d.removed = true
		if ctx.Err() != nil {
			d.cancelledCleanup = true
		}
		return "", nil
	}
	// Past the removals, an inspect is the cleanup looking for what is left.
	if d.removed && strings.Contains(call, " inspect ") || d.removed && strings.HasPrefix(call, "inspect") {
		if d.leftover != "" && strings.Contains(call, d.leftover) {
			return "[]", nil
		}
		return "", errors.New("Error: No such object: " + call)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if d.failOn != "" && strings.Contains(call, d.failOn) {
		return "", errors.New("docker failed: " + call)
	}
	for key, answer := range d.answers {
		if strings.Contains(call, key) {
			return answer, nil
		}
	}
	return "", nil
}

// healthyServer is what a working container looks like from the host.
func healthyServer(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("asked for %q, want /health", r.URL.Path)
		}
		fmt.Fprint(w, "ok")
	}))
	t.Cleanup(ts.Close)
	return ts.Listener.Addr().String()
}

// workingDocker answers every question the way a good image does.
func workingDocker(t *testing.T) *fakeDocker {
	t.Helper()
	return &fakeDocker{answers: map[string]string{
		"{{.State.Health.Status}}": "healthy",
		"port " + testName:         healthyServer(t),
		"stat -c":                  nonrootUID,
	}}
}

func newCheck(d *fakeDocker, out io.Writer) imageCheck {
	return imageCheck{
		name: testName,
		out:  out,
		stream: func(ctx context.Context, args ...string) error {
			_, err := d.handle(ctx, args)
			return err
		},
		query: func(ctx context.Context, args ...string) (string, error) {
			return d.handle(ctx, args)
		},
		healthyWithin: 50 * time.Millisecond,
		answerWithin:  50 * time.Millisecond,
		poll:          5 * time.Millisecond,
	}
}

// assertEverythingRemoved fails unless the container, the volume and the image
// were all removed, containers first because they hold the other two.
func assertEverythingRemoved(t *testing.T, d *fakeDocker) {
	t.Helper()
	removals := []string{
		"rm --force " + testName + " " + testName + "-volume",
		"volume rm --force " + testName,
		"image rm --force " + testName,
	}
	last := -1
	for _, want := range removals {
		at := slices.Index(d.calls, want)
		if at < 0 {
			t.Fatalf("no %q in calls %q", want, d.calls)
		}
		if at < last {
			t.Errorf("%q ran out of order in %q", want, d.calls)
		}
		last = at
	}
}

func TestRunPassesAGoodImageAndRemovesEverything(t *testing.T) {
	d := workingDocker(t)
	var out bytes.Buffer

	if err := newCheck(d, &out).run(t.Context()); err != nil {
		t.Fatalf("run() = %v\n%s", err, out.String())
	}

	assertEverythingRemoved(t, d)
	for _, want := range []string{"healthcheck passed", "/health answered ok on", "/data is owned by uid 65532", "uid 65532 can write to /data", "image check passed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q is missing %q", out.String(), want)
		}
	}
}

func TestRunPublishesThePortOnLoopbackAndLetsDockerPickTheHostPort(t *testing.T) {
	d := workingDocker(t)

	if err := newCheck(d, io.Discard).run(t.Context()); err != nil {
		t.Fatalf("run() = %v", err)
	}

	started := slices.ContainsFunc(d.calls, func(call string) bool {
		return strings.HasPrefix(call, "run --detach") && strings.Contains(call, "--publish 127.0.0.1::8080")
	})
	if !started {
		t.Errorf("no container started with a published port in %q", d.calls)
	}
}

func TestRunPullsBusyboxOnlyWhenMissing(t *testing.T) {
	tests := []struct {
		name     string
		failOn   string
		wantPull bool
	}{
		{name: "an image already here is not pulled"},
		{name: "a missing image is pulled", failOn: "image inspect " + busybox, wantPull: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := workingDocker(t)
			d.failOn = tt.failOn

			if err := newCheck(d, io.Discard).run(t.Context()); err != nil {
				t.Fatalf("run() = %v", err)
			}

			if got := slices.Contains(d.calls, "pull "+busybox); got != tt.wantPull {
				t.Errorf("pulled = %v, want %v, calls %q", got, tt.wantPull, d.calls)
			}
		})
	}
}

func TestRunFailsAndStillRemovesEverything(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	unreachable := closed.Addr().String()
	closed.Close()

	tests := []struct {
		name    string
		failOn  string
		answers map[string]string
		wantErr string
	}{
		{name: "the build fails", failOn: "build ", wantErr: "docker failed: build"},
		{name: "the volume can't be created", failOn: "volume create", wantErr: "volume create"},
		{name: "the container can't start", failOn: "run --detach", wantErr: "run --detach"},
		{name: "the container never gets healthy", answers: map[string]string{"{{.State.Health.Status}}": "starting"}, wantErr: `"starting"`},
		{name: "the healthcheck command fails", failOn: "/invend healthcheck", wantErr: "healthcheck command failed"},
		{name: "the published port has no mapping", failOn: "port " + testName, wantErr: "port " + testName},
		{name: "nothing answers on the published port", answers: map[string]string{"port " + testName: unreachable}, wantErr: "published port"},
		{name: "the volume has the wrong owner", answers: map[string]string{"stat -c": "0"}, wantErr: "owned by uid 0"},
		{name: "the volume can't be written", failOn: "touch /data", wantErr: "cannot write to /data"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := workingDocker(t)
			d.failOn = tt.failOn
			for key, answer := range tt.answers {
				d.answers[key] = answer
			}

			err := newCheck(d, io.Discard).run(t.Context())

			if err == nil {
				t.Fatal("run() = nil, want a failure")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("run() = %q, want it to contain %q", err, tt.wantErr)
			}
			if !slices.Contains(d.calls, "logs "+testName) {
				t.Errorf("no container logs shown for the failure, calls %q", d.calls)
			}
			assertEverythingRemoved(t, d)
		})
	}
}

func TestRunStillRemovesEverythingWhenInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := workingDocker(t)
	d.onCall = func(call string) {
		if strings.HasPrefix(call, "exec ") {
			cancel()
		}
	}

	err := newCheck(d, io.Discard).run(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("run() = %v, want the cancellation", err)
	}
	if d.cancelledCleanup {
		t.Error("the cleanup ran on the cancelled context, so its commands would never start")
	}
	assertEverythingRemoved(t, d)
}

func TestRunReportsAnythingLeftBehind(t *testing.T) {
	tests := []struct {
		name     string
		leftover string
		wantErr  string
	}{
		{name: "a container", leftover: "container inspect " + testName, wantErr: "container " + testName + " was not removed"},
		{name: "a volume", leftover: "volume inspect", wantErr: "volume " + testName + " was not removed"},
		{name: "an image", leftover: "image inspect " + testName, wantErr: "image " + testName + " was not removed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := workingDocker(t)
			d.leftover = tt.leftover

			err := newCheck(d, io.Discard).run(t.Context())

			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("run() = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestAssertGoneRefusesToGuessWhenDockerStopsAnswering(t *testing.T) {
	c := imageCheck{query: func(context.Context, ...string) (string, error) {
		return "", errors.New("Cannot connect to the Docker daemon")
	}}

	err := c.assertGone(t.Context(), "volume", testName)

	if err == nil || !strings.Contains(err.Error(), "could not confirm") {
		t.Errorf("assertGone() = %v, want it to say it could not confirm", err)
	}
}

func TestFirstAddr(t *testing.T) {
	tests := []struct {
		name     string
		mappings string
		want     string
		wantErr  bool
	}{
		{name: "one address", mappings: "127.0.0.1:49153", want: "127.0.0.1:49153"},
		{name: "the first of several", mappings: "127.0.0.1:49153\n[::1]:49153", want: "127.0.0.1:49153"},
		{name: "a line ending from Windows", mappings: "127.0.0.1:49153\r\n", want: "127.0.0.1:49153"},
		{name: "nothing", mappings: "", wantErr: true},
		{name: "not an address", mappings: "nonsense", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := firstAddr(tt.mappings)
			if (err != nil) != tt.wantErr {
				t.Fatalf("firstAddr() error = %v, want error %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("firstAddr() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAskHealthWantsTheRealAnswer(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{name: "200 ok passes", status: http.StatusOK, body: "ok"},
		{name: "a server error fails", status: http.StatusServiceUnavailable, body: "ok", wantErr: true},
		{name: "another page fails", status: http.StatusOK, body: "welcome", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			}))
			defer ts.Close()

			err := askHealth(t.Context(), ts.Listener.Addr().String())

			if (err != nil) != tt.wantErr {
				t.Errorf("askHealth() = %v, want error %v", err, tt.wantErr)
			}
		})
	}
}

func TestAskHealthFailsOnAConnectionThatSaysNothing(t *testing.T) {
	// Docker's forwarder accepts for a port nothing is listening on behind it,
	// then drops the connection, which is what this does.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()

	if err := askHealth(t.Context(), listener.Addr().String()); err == nil {
		t.Error("askHealth() = nil, want an error")
	}
}

func TestSleepReturnsAtOnceWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("sleep() = %v, want the cancellation", err)
	}
}
