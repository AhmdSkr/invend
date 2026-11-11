// Command imagecheck proves the image runs as built, under the compose file's
// restrictions: it boots, reports healthy, answers on a published port, its
// non-root user owns and can write a fresh named volume on /data, its database
// lives on that volume and survives a restart, every stop ends in exit code 0
// rather than a kill, backup works in the running container, restore is
// refused while the server runs, and a backup copied out to the host and back
// into /data the way the README says restores once the server is stopped. It
// removes everything it creates, however it ends.
//
// Usage: go run ./internal/tools/imagecheck
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/tools/runner"
)

const (
	logPath = "dist/image-check.log"
	// By digest, because a tag can be moved.
	busybox    = "busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"
	nonrootUID = "65532"

	// The port the server listens on inside the container, its default.
	containerPort = "8080"

	// Where the image puts the database, two backups taken beside it, and
	// where one of them lands when copied back in from the host.
	dbFile        = "/data/invend.db"
	beforeRestart = "/data/before-restart.db"
	afterRestart  = "/data/after-restart.db"
	fromHost      = "/data/from-host.db"

	// Seconds a stop may take, the compose file's stop_grace_period.
	stopGrace = "30"
)

// cleanupLimit bounds the removals, which can't use the run's context because a
// Ctrl+C has already cancelled that by the time they are needed.
const cleanupLimit = 2 * time.Minute

// requestLimit bounds one request to the container, so a port that accepts and
// then says nothing costs a retry rather than the whole wait.
const requestLimit = 3 * time.Second

func main() {
	os.Exit(runner.Main(logPath, func(ctx context.Context, root string, out io.Writer) error {
		hostDir, err := os.MkdirTemp("", "invend-image-check-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(hostDir)
		c := imageCheck{
			name:    fmt.Sprintf("invend-image-check-%d", os.Getpid()),
			out:     out,
			hostDir: hostDir,
			stream: func(ctx context.Context, args ...string) error {
				return runner.Run(ctx, out, root, "docker", args...)
			},
			query: func(ctx context.Context, args ...string) (string, error) {
				return runner.Output(ctx, root, "docker", args...)
			},
			healthyWithin: 30 * time.Second,
			answerWithin:  15 * time.Second,
			poll:          time.Second,
		}
		return c.run(ctx)
	}))
}

// imageCheck is one run. Its Docker calls are fields so the order of the checks
// and the cleanup can be tested without Docker.
type imageCheck struct {
	// name names the image, the volume and the main container alike.
	name string
	out  io.Writer
	// hostDir holds the backup while it is out on the host.
	hostDir string
	// stream runs a docker command with its output shown as it comes.
	stream func(ctx context.Context, args ...string) error
	// query runs a docker command and returns its output.
	query func(ctx context.Context, args ...string) (string, error)

	healthyWithin time.Duration
	answerWithin  time.Duration
	poll          time.Duration
}

// helper names the short-lived containers that look at the volume. Even these
// have names, so a stop that lands while one runs can still remove it, and the
// volume it holds on to with it.
func (c imageCheck) helper() string {
	return c.name + "-volume"
}

// restorer names the one-off containers that run restore, as compose run does.
func (c imageCheck) restorer() string {
	return c.name + "-restore"
}

// deployed is what the compose file asks of every container, so the checks see
// the read-only root and the writable /tmp a deployment gets.
func (c imageCheck) deployed() []string {
	return []string{
		"--read-only", "--tmpfs", "/tmp:size=64m,mode=1777",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges:true",
		"--volume", c.name + ":/data",
	}
}

func (c imageCheck) step(text string) {
	fmt.Fprintln(c.out, "==", text)
}

func (c imageCheck) run(ctx context.Context) (err error) {
	defer func() {
		// The container's own account is what explains a failed check, and an
		// interrupted run has no failure to explain.
		if err != nil && ctx.Err() == nil {
			_ = c.stream(ctx, "logs", c.name)
		}
		err = errors.Join(err, c.cleanup())
	}()

	c.step("building image, slow the first time")
	if err := c.stream(ctx, "build", "--progress=plain", "--tag", c.name, "."); err != nil {
		return err
	}

	if _, err := c.query(ctx, "image", "inspect", busybox); err != nil {
		c.step("pulling " + busybox)
		if err := c.stream(ctx, "pull", busybox); err != nil {
			return err
		}
	}

	c.step("starting with a new named volume and a published port")
	if _, err := c.query(ctx, "volume", "create", c.name); err != nil {
		return err
	}
	// The host port is left to Docker, so the check can't collide with whatever
	// else the machine is running.
	args := append([]string{"run", "--detach", "--name", c.name}, c.deployed()...)
	if _, err := c.query(ctx, append(args, "--publish", "127.0.0.1::"+containerPort, c.name)...); err != nil {
		return err
	}

	c.step("waiting for healthy")
	if err := c.waitHealthy(ctx); err != nil {
		return err
	}
	if err := c.stream(ctx, "exec", c.name, "/invend", "healthcheck"); err != nil {
		return fmt.Errorf("healthcheck command failed: %w", err)
	}
	fmt.Fprintln(c.out, "healthcheck passed")

	// The checks above run inside the container and go through its loopback, so
	// they pass even when the server listens on nothing else and no published
	// port can ever reach it. Only asking from the host shows that.
	c.step("asking /health from the host")
	addr, err := c.publishedAddr(ctx)
	if err != nil {
		return err
	}
	if err := c.waitForAnswer(ctx, addr); err != nil {
		return err
	}
	fmt.Fprintln(c.out, "/health answered ok on", addr)

	if err := c.checkVolume(ctx); err != nil {
		return err
	}
	if err := c.checkRestart(ctx); err != nil {
		return err
	}
	if err := c.checkRestore(ctx); err != nil {
		return err
	}
	c.step("image check passed")
	return nil
}

func (c imageCheck) waitHealthy(ctx context.Context) error {
	var status string
	deadline := time.Now().Add(c.healthyWithin)
	for {
		var err error
		status, err = c.query(ctx, "inspect", "--format", "{{.State.Health.Status}}", c.name)
		if err != nil {
			return err
		}
		if status == "healthy" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("container is %q after %v", status, c.healthyWithin)
		}
		if err := sleep(ctx, c.poll); err != nil {
			return err
		}
	}
}

// publishedAddr asks Docker which host address it gave the container's port.
func (c imageCheck) publishedAddr(ctx context.Context) (string, error) {
	mappings, err := c.query(ctx, "port", c.name, containerPort+"/tcp")
	if err != nil {
		return "", err
	}
	return firstAddr(mappings)
}

// firstAddr takes the first line of what docker port prints, one per address.
func firstAddr(mappings string) (string, error) {
	first, _, _ := strings.Cut(mappings, "\n")
	first = strings.TrimSpace(first)
	if _, _, err := net.SplitHostPort(first); err != nil {
		return "", fmt.Errorf("docker port printed %q: %w", mappings, err)
	}
	return first, nil
}

// waitForAnswer retries because a healthy container's published port can take a
// moment longer to start forwarding.
func (c imageCheck) waitForAnswer(ctx context.Context, addr string) error {
	deadline := time.Now().Add(c.answerWithin)
	for {
		err := askHealth(ctx, addr)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("/health on published port %s gave no answer in %v, is the server listening on every interface? %w", addr, c.answerWithin, err)
		}
		if err := sleep(ctx, c.poll); err != nil {
			return err
		}
	}
}

// askHealth requires the real answer, not a connection: Docker's port forwarder
// can accept one with nothing behind it. It skips any configured proxy, which
// could answer in the server's place or fail to reach this host at all.
func askHealth(ctx context.Context, addr string) error {
	client := http.Client{
		Timeout:   requestLimit,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		return fmt.Errorf("answered %s %q, want 200 \"ok\"", resp.Status, body)
	}
	return nil
}

// checkVolume is the reason for the fresh volume: Docker seeds a new volume from
// the image's directory, ownership included, so a root-owned /data in the image
// leaves the server unable to write its data.
func (c imageCheck) checkVolume(ctx context.Context) error {
	c.step("checking the volume")
	mount := c.name + ":/data"

	owner, err := c.query(ctx, "run", "--rm", "--name", c.helper(), "--volume", mount, busybox, "stat", "-c", "%u", "/data")
	if err != nil {
		return err
	}
	if owner != nonrootUID {
		return fmt.Errorf("/data is owned by uid %s, expected %s", owner, nonrootUID)
	}
	fmt.Fprintln(c.out, "/data is owned by uid", owner)

	// Ownership alone doesn't show the mode lets that user write, so write as it.
	user := nonrootUID + ":" + nonrootUID
	if err := c.stream(ctx, "run", "--rm", "--name", c.helper(), "--user", user, "--volume", mount, busybox, "touch", "/data/.write-check"); err != nil {
		return fmt.Errorf("uid %s cannot write to /data: %w", nonrootUID, err)
	}
	fmt.Fprintf(c.out, "uid %s can write to /data\n", nonrootUID)
	return nil
}

// checkRestart proves the database is the volume's file, not one in the
// container's own layer, which a new container would not have.
func (c imageCheck) checkRestart(ctx context.Context) error {
	c.step("checking the database is on the volume")
	before, err := c.inode(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintln(c.out, dbFile, "is on the volume, inode", before)

	c.step("backing up inside the running container")
	if err := c.backup(ctx, beforeRestart); err != nil {
		return err
	}

	// A stop and a start rather than docker restart: a running container's exit
	// code reads 0, so after a restart a killed server would not show.
	c.step("restarting the container")
	if err := c.stop(ctx); err != nil {
		return err
	}
	if err := c.stream(ctx, "start", c.name); err != nil {
		return err
	}
	if err := c.waitHealthy(ctx); err != nil {
		return fmt.Errorf("after the restart: %w", err)
	}
	after, err := c.inode(ctx)
	if err != nil {
		return err
	}
	if after != before {
		return fmt.Errorf("%s is inode %s after the restart, was %s: the database was replaced", dbFile, after, before)
	}
	fmt.Fprintln(c.out, dbFile, "survived the restart, inode", after)
	if _, err := c.size(ctx, beforeRestart); err != nil {
		return fmt.Errorf("the backup did not survive the restart: %w", err)
	}
	fmt.Fprintln(c.out, beforeRestart, "survived the restart")

	c.step("backing up again after the restart")
	return c.backup(ctx, afterRestart)
}

// checkRestore runs restore the way the compose instructions do, in a fresh
// container on the same volume.
func (c imageCheck) checkRestore(ctx context.Context) error {
	c.step("restore must be refused while the server runs")
	_, err := c.query(ctx, c.restoreArgs(afterRestart)...)
	if err := refusedAsInUse(ctx, err); err != nil {
		return err
	}
	fmt.Fprintln(c.out, "restore was refused: the database is in use")

	c.step("restoring with the server stopped")
	if err := c.stop(ctx); err != nil {
		return err
	}
	if err := c.copyFromHost(ctx); err != nil {
		return err
	}
	if err := c.stream(ctx, c.restoreArgs(fromHost)...); err != nil {
		return fmt.Errorf("restore with the server stopped failed: %w", err)
	}
	listing, err := c.query(ctx, "run", "--rm", "--name", c.helper(), "--volume", c.name+":/data", busybox, "ls", "-1", "/data")
	if err != nil {
		return err
	}
	prefix := path.Base(dbFile) + ".before-restore-"
	kept, ok := entryWithPrefix(listing, prefix)
	if !ok {
		return fmt.Errorf("restore kept no %s* in /data, which holds %q", prefix, listing)
	}
	fmt.Fprintln(c.out, "restore kept the previous database as", kept)

	c.step("starting on the restored database")
	if err := c.stream(ctx, "start", c.name); err != nil {
		return err
	}
	if err := c.waitHealthy(ctx); err != nil {
		return fmt.Errorf("after the restore: %w", err)
	}
	fmt.Fprintln(c.out, "healthy on the restored database")
	return nil
}

// copyFromHost takes a backup out to the host and back into /data, as the
// README's restore does. docker cp makes what it copies in root's, and a
// backup is owner-only, so without --archive the server can't read it;
// --archive gives the copy to the image's user instead.
func (c imageCheck) copyFromHost(ctx context.Context) error {
	local := filepath.Join(c.hostDir, path.Base(fromHost))
	if err := c.stream(ctx, "cp", c.name+":"+beforeRestart, local); err != nil {
		return fmt.Errorf("copying the backup out to the host failed: %w", err)
	}
	if err := c.stream(ctx, "cp", "--archive", local, c.name+":"+fromHost); err != nil {
		return fmt.Errorf("copying the backup back into /data failed: %w", err)
	}
	owner, err := c.stat(ctx, "%u", fromHost)
	if err != nil {
		return err
	}
	if owner != nonrootUID {
		return fmt.Errorf("%s copied in from the host is owned by uid %s, expected %s", fromHost, owner, nonrootUID)
	}
	fmt.Fprintln(c.out, fromHost, "copied in from the host is owned by uid", owner)
	return nil
}

// stop stops the server and wants it to have exited 0. docker stop succeeds
// even when the server outlives the grace period and is killed; only the exit
// code shows that.
func (c imageCheck) stop(ctx context.Context) error {
	if err := c.stream(ctx, "stop", "--timeout", stopGrace, c.name); err != nil {
		return err
	}
	code, err := c.query(ctx, "inspect", "--format", "{{.State.ExitCode}}", c.name)
	if err != nil {
		return err
	}
	if code != "0" {
		return fmt.Errorf("the server exited %s when stopped, want 0 (137 means it was killed after the %s second grace period)", code, stopGrace)
	}
	fmt.Fprintln(c.out, "the server stopped with exit code 0")
	return nil
}

func (c imageCheck) restoreArgs(backup string) []string {
	args := append([]string{"run", "--rm", "--name", c.restorer()}, c.deployed()...)
	return append(args, c.name, "restore", backup)
}

// refusedAsInUse wants a restore to have failed because the database is in
// use: failing for any other reason would hide that nothing refused it.
func refusedAsInUse(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case err == nil:
		return errors.New("restore succeeded while the server was running")
	case !strings.Contains(err.Error(), "database is in use"):
		return fmt.Errorf("restore failed, but not because the server was running: %w", err)
	}
	return nil
}

// backup runs backup in the running container, then looks for the result from
// outside it, on the volume.
func (c imageCheck) backup(ctx context.Context, target string) error {
	if err := c.stream(ctx, "exec", c.name, "/invend", "backup", target); err != nil {
		return fmt.Errorf("backup in the running container failed: %w", err)
	}
	size, err := c.size(ctx, target)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "%s is on the volume, %d bytes\n", target, size)
	return nil
}

// inode identifies the database file, so a restart that recreated it shows.
func (c imageCheck) inode(ctx context.Context) (string, error) {
	inode, err := c.stat(ctx, "%i", dbFile)
	if err != nil {
		return "", fmt.Errorf("no database on the volume: %w", err)
	}
	return inode, nil
}

func (c imageCheck) size(ctx context.Context, file string) (int64, error) {
	raw, err := c.stat(ctx, "%s", file)
	if err != nil {
		return 0, err
	}
	return parseSize(file, raw)
}

func (c imageCheck) stat(ctx context.Context, format, file string) (string, error) {
	return c.query(ctx, "run", "--rm", "--name", c.helper(), "--volume", c.name+":/data", busybox, "stat", "-c", format, file)
}

// parseSize wants a size above zero: SQLite never writes an empty database.
func parseSize(file, raw string) (int64, error) {
	size, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("stat printed %q for %s: %w", raw, file, err)
	}
	if size <= 0 {
		return 0, fmt.Errorf("%s is empty", file)
	}
	return size, nil
}

// entryWithPrefix finds the first line of an ls listing that starts with prefix.
func entryWithPrefix(listing, prefix string) (string, bool) {
	for line := range strings.Lines(listing) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, prefix) {
			return line, true
		}
	}
	return "", false
}

// cleanup removes everything the run may have created, containers first because
// they hold the volume and the image. It then looks for what is left rather than
// trusting the removals, which fail harmlessly for what never got created.
func (c imageCheck) cleanup() error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupLimit)
	defer cancel()

	c.step("removing the containers, volume and image")
	_, _ = c.query(ctx, "rm", "--force", c.name, c.helper(), c.restorer())
	_, _ = c.query(ctx, "volume", "rm", "--force", c.name)
	_, _ = c.query(ctx, "image", "rm", "--force", c.name)

	return errors.Join(
		c.assertGone(ctx, "container", c.name),
		c.assertGone(ctx, "container", c.helper()),
		c.assertGone(ctx, "container", c.restorer()),
		c.assertGone(ctx, "volume", c.name),
		c.assertGone(ctx, "image", c.name),
	)
}

// assertGone treats only Docker saying the thing doesn't exist as proof, since a
// lookup can also fail because Docker itself stopped answering.
func (c imageCheck) assertGone(ctx context.Context, kind, name string) error {
	_, err := c.query(ctx, kind, "inspect", name)
	if err == nil {
		return fmt.Errorf("%s %s was not removed", kind, name)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "no such") {
		return fmt.Errorf("could not confirm %s %s was removed: %w", kind, name, err)
	}
	return nil
}

// sleep waits for d, or returns at once when ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
