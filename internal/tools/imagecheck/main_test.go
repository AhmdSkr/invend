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
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testName    = "invend-image-check-test"
	testHostDir = "host"
)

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
	// running tracks the server container, so a restore can be refused while
	// it runs, as the real one is, unless restoreIgnoresServer.
	running              bool
	restoreIgnoresServer bool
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
	switch {
	case strings.HasPrefix(call, "run --detach"), strings.HasPrefix(call, "start "):
		d.running = true
	case strings.HasPrefix(call, "stop "):
		d.running = false
	case strings.Contains(call, " restore ") && d.running && !d.restoreIgnoresServer:
		return "", errors.New("invend: restore /data/invend.db: database is in use; stop the server first")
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
		"{{.State.ExitCode}}":      "0",
		"port " + testName:         healthyServer(t),
		"stat -c %u":               nonrootUID,
		"stat -c %i":               "1234",
		"stat -c %s":               "4096",
		"ls -1 /data":              "after-restart.db\nbefore-restart.db\ninvend.db\ninvend.db.before-restore-20261111T120000Z",
	}}
}

func newCheck(d *fakeDocker, out io.Writer) imageCheck {
	return imageCheck{
		name:    testName,
		out:     out,
		hostDir: testHostDir,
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
		"rm --force " + testName + " " + testName + "-volume " + testName + "-restore",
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
	for _, want := range []string{
		"healthcheck passed", "/health answered ok on", "/data is owned by uid 65532", "uid 65532 can write to /data",
		"/data/invend.db is on the volume, inode 1234",
		"/data/before-restart.db is on the volume, 4096 bytes",
		"the server stopped with exit code 0",
		"/data/invend.db survived the restart, inode 1234",
		"/data/before-restart.db survived the restart",
		"/data/after-restart.db is on the volume, 4096 bytes",
		"restore was refused: the database is in use",
		"/data/from-host.db copied in from the host is owned by uid 65532",
		"restore kept the previous database as invend.db.before-restore-20261111T120000Z",
		"healthy on the restored database",
		"image check passed",
	} {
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

func TestRunGivesServerAndRestoreTheComposeRestrictions(t *testing.T) {
	d := workingDocker(t)

	if err := newCheck(d, io.Discard).run(t.Context()); err != nil {
		t.Fatalf("run() = %v", err)
	}

	want := "--read-only --tmpfs /tmp:size=64m,mode=1777 --cap-drop ALL --security-opt no-new-privileges:true --volume " + testName + ":/data"
	for _, prefix := range []string{"run --detach --name " + testName + " ", "run --rm --name " + testName + "-restore "} {
		found := false
		for _, call := range d.calls {
			if strings.HasPrefix(call, prefix) {
				found = true
				if !strings.Contains(call, want) {
					t.Errorf("%q lacks %q", call, want)
				}
			}
		}
		if !found {
			t.Errorf("no call starting %q in %q", prefix, d.calls)
		}
	}
}

func TestRunRestoresOnlyWithTheServerStopped(t *testing.T) {
	d := workingDocker(t)

	if err := newCheck(d, io.Discard).run(t.Context()); err != nil {
		t.Fatalf("run() = %v", err)
	}

	// The restart stops and starts the server too, earlier, so the last of each.
	refused := slices.IndexFunc(d.calls, func(call string) bool { return strings.HasSuffix(call, "restore "+afterRestart) })
	stopped := lastIndexFunc(d.calls, func(call string) bool { return strings.HasPrefix(call, "stop ") })
	copiedOut := slices.Index(d.calls, "cp "+testName+":"+beforeRestart+" "+filepath.Join(testHostDir, "from-host.db"))
	copiedIn := slices.IndexFunc(d.calls, func(call string) bool { return strings.HasPrefix(call, "cp --archive ") })
	restored := slices.IndexFunc(d.calls, func(call string) bool { return strings.HasSuffix(call, "restore "+fromHost) })
	started := lastIndexFunc(d.calls, func(call string) bool { return strings.HasPrefix(call, "start ") })
	if refused < 0 || !(refused < stopped && stopped < copiedOut && copiedOut < copiedIn && copiedIn < restored && restored < started) {
		t.Errorf("want refused restore, stop, copy out, copy in, restore, start in that order, calls %q", d.calls)
	}
}

func lastIndexFunc(s []string, f func(string) bool) int {
	for i := len(s) - 1; i >= 0; i-- {
		if f(s[i]) {
			return i
		}
	}
	return -1
}

// docker restart would leave the exit code of the stop unreadable, so the
// restart is a stop, a look at the exit code, and a start.
func TestRunChecksTheExitCodeAfterEveryStop(t *testing.T) {
	d := workingDocker(t)

	if err := newCheck(d, io.Discard).run(t.Context()); err != nil {
		t.Fatalf("run() = %v", err)
	}

	if slices.ContainsFunc(d.calls, func(call string) bool { return strings.HasPrefix(call, "restart ") }) {
		t.Fatalf("docker restart used, calls %q", d.calls)
	}
	stops := 0
	for i, call := range d.calls {
		if !strings.HasPrefix(call, "stop ") {
			continue
		}
		stops++
		if i+1 >= len(d.calls) || !strings.Contains(d.calls[i+1], "{{.State.ExitCode}}") {
			t.Errorf("stop at %d not followed by an exit code check, calls %q", i, d.calls)
		}
	}
	if stops != 2 {
		t.Errorf("%d stops, want 2: the restart and the restore, calls %q", stops, d.calls)
	}
}

// Without --archive, docker cp leaves the copy root's and an owner-only backup
// unreadable to the server, so the copy back in must keep it.
func TestRunCopiesTheBackupInForTheImagesUser(t *testing.T) {
	d := workingDocker(t)

	if err := newCheck(d, io.Discard).run(t.Context()); err != nil {
		t.Fatalf("run() = %v", err)
	}

	want := "cp --archive " + filepath.Join(testHostDir, "from-host.db") + " " + testName + ":" + fromHost
	if !slices.Contains(d.calls, want) {
		t.Errorf("no %q in calls %q", want, d.calls)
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
		name         string
		failOn       string
		answers      map[string]string
		ignoreServer bool
		onCall       func(d *fakeDocker, call string)
		wantErr      string
	}{
		{name: "the build fails", failOn: "build ", wantErr: "docker failed: build"},
		{name: "the volume can't be created", failOn: "volume create", wantErr: "volume create"},
		{name: "the container can't start", failOn: "run --detach", wantErr: "run --detach"},
		{name: "the container never gets healthy", answers: map[string]string{"{{.State.Health.Status}}": "starting"}, wantErr: `"starting"`},
		{name: "the healthcheck command fails", failOn: "/invend healthcheck", wantErr: "healthcheck command failed"},
		{name: "the published port has no mapping", failOn: "port " + testName, wantErr: "port " + testName},
		{name: "nothing answers on the published port", answers: map[string]string{"port " + testName: unreachable}, wantErr: "published port"},
		{name: "the volume has the wrong owner", answers: map[string]string{"stat -c %u": "0"}, wantErr: "owned by uid 0"},
		{name: "the volume can't be written", failOn: "touch /data", wantErr: "cannot write to /data"},
		{name: "the database is not on the volume", failOn: "stat -c %i", wantErr: "no database on the volume"},
		{name: "backup fails in the running container", failOn: "/invend backup " + beforeRestart, wantErr: "backup in the running container failed"},
		{name: "the backup is empty", answers: map[string]string{"stat -c %s": "0"}, wantErr: "is empty"},
		{name: "the server is killed on the restart's stop", answers: map[string]string{"{{.State.ExitCode}}": "137"}, wantErr: "exited 137 when stopped"},
		{name: "the server can't start again on the restart", failOn: "start " + testName, wantErr: "docker failed: start"},
		{
			name: "the server is not healthy after the restart",
			onCall: func(d *fakeDocker, call string) {
				if strings.HasPrefix(call, "start ") {
					d.answers["{{.State.Health.Status}}"] = "unhealthy"
				}
			},
			wantErr: "after the restart",
		},
		{
			name: "the restart replaces the database",
			onCall: func(d *fakeDocker, call string) {
				if strings.HasPrefix(call, "start ") {
					d.answers["stat -c %i"] = "5678"
				}
			},
			wantErr: "the database was replaced",
		},
		{
			name: "the backup is gone after the restart",
			onCall: func(d *fakeDocker, call string) {
				if strings.HasPrefix(call, "start ") {
					d.failOn = "stat -c %s " + beforeRestart
				}
			},
			wantErr: "the backup did not survive the restart",
		},
		{name: "restore works while the server runs", ignoreServer: true, wantErr: "restore succeeded while the server was running"},
		{name: "restore fails for another reason while the server runs", failOn: "restore " + afterRestart, wantErr: "not because the server was running"},
		{name: "the server can't be stopped", failOn: "stop ", wantErr: "docker failed: stop"},
		{
			name: "the server is killed on the stop before the restore",
			onCall: func(d *fakeDocker, call string) {
				if strings.HasSuffix(call, "restore "+afterRestart) {
					d.answers["{{.State.ExitCode}}"] = "137"
				}
			},
			wantErr: "exited 137 when stopped",
		},
		{name: "the backup can't be copied out to the host", failOn: "cp " + testName + ":", wantErr: "copying the backup out to the host failed"},
		{name: "the backup can't be copied back in", failOn: "cp --archive", wantErr: "copying the backup back into /data failed"},
		{
			name: "the backup copied back in is root's",
			onCall: func(d *fakeDocker, call string) {
				if strings.HasPrefix(call, "cp --archive ") {
					d.answers["stat -c %u"] = "0"
				}
			},
			wantErr: "copied in from the host is owned by uid 0",
		},
		{name: "restore fails with the server stopped", failOn: "restore " + fromHost, wantErr: "restore with the server stopped failed"},
		{name: "restore keeps no previous database", answers: map[string]string{"ls -1 /data": "invend.db\nbefore-restart.db"}, wantErr: "kept no invend.db.before-restore-"},
		{
			name: "the server can't start after the restore",
			onCall: func(d *fakeDocker, call string) {
				if strings.HasSuffix(call, "restore "+fromHost) {
					d.failOn = "start " + testName
				}
			},
			wantErr: "docker failed: start",
		},
		{
			name: "the server is not healthy after the restore",
			onCall: func(d *fakeDocker, call string) {
				if strings.HasSuffix(call, "restore "+fromHost) {
					d.answers["{{.State.Health.Status}}"] = "unhealthy"
				}
			},
			wantErr: "after the restore",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := workingDocker(t)
			d.failOn = tt.failOn
			d.restoreIgnoresServer = tt.ignoreServer
			for key, answer := range tt.answers {
				d.answers[key] = answer
			}
			if tt.onCall != nil {
				d.onCall = func(call string) { tt.onCall(d, call) }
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

func TestParseSize(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int64
		wantErr string
	}{
		{name: "a size", raw: "4096", want: 4096},
		{name: "a line ending from Windows", raw: "4096\r\n", want: 4096},
		{name: "empty file", raw: "0", wantErr: "is empty"},
		{name: "not a number", raw: "nonsense", wantErr: "stat printed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSize("/data/x.db", tt.raw)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseSize() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("parseSize() = %d, %v, want %d", got, err, tt.want)
			}
		})
	}
}

func TestEntryWithPrefix(t *testing.T) {
	tests := []struct {
		name    string
		listing string
		want    string
		wantOK  bool
	}{
		{name: "found among others", listing: "a.db\ninvend.db\ninvend.db.before-restore-1\n", want: "invend.db.before-restore-1", wantOK: true},
		{name: "a line ending from Windows", listing: "invend.db.before-restore-1\r\n", want: "invend.db.before-restore-1", wantOK: true},
		{name: "only the database", listing: "invend.db\n"},
		{name: "nothing", listing: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := entryWithPrefix(tt.listing, "invend.db.before-restore-")
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("entryWithPrefix() = %q, %v, want %q, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestRefusedAsInUse(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	tests := []struct {
		name    string
		ctx     context.Context
		err     error
		wantErr string
	}{
		{name: "refused as in use", ctx: t.Context(), err: errors.New("invend: restore x: database is in use; stop the server first")},
		{name: "not refused", ctx: t.Context(), wantErr: "succeeded while the server was running"},
		{name: "failed for another reason", ctx: t.Context(), err: errors.New("no such file"), wantErr: "not because the server was running"},
		{name: "interrupted", ctx: cancelled, err: errors.New("killed"), wantErr: "context canceled"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := refusedAsInUse(tt.ctx, tt.err)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("refusedAsInUse() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("refusedAsInUse() = %v, want it to contain %q", err, tt.wantErr)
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
