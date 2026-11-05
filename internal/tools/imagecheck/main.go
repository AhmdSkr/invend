// Command imagecheck proves the image runs as built: it boots, reports healthy,
// answers on a published port, and its non-root user owns and can write a fresh
// named volume on /data. It removes everything it creates, however it ends.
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
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/tools/runner"
)

const (
	logPath    = "dist/image-check.log"
	busybox    = "busybox:1.37.0"
	nonrootUID = "65532"

	// The port the server listens on inside the container, its default.
	containerPort = "8080"
)

// cleanupLimit bounds the removals, which can't use the run's context because a
// Ctrl+C has already cancelled that by the time they are needed.
const cleanupLimit = 2 * time.Minute

// requestLimit bounds one request to the container, so a port that accepts and
// then says nothing costs a retry rather than the whole wait.
const requestLimit = 3 * time.Second

func main() {
	os.Exit(runner.Main(logPath, func(ctx context.Context, root string, out io.Writer) error {
		c := imageCheck{
			name: fmt.Sprintf("invend-image-check-%d", os.Getpid()),
			out:  out,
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
	if _, err := c.query(ctx, "run", "--detach", "--name", c.name, "--volume", c.name+":/data",
		"--publish", "127.0.0.1::"+containerPort, c.name); err != nil {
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

	return c.checkVolume(ctx)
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

	c.step("image check passed")
	return nil
}

// cleanup removes everything the run may have created, containers first because
// they hold the volume and the image. It then looks for what is left rather than
// trusting the removals, which fail harmlessly for what never got created.
func (c imageCheck) cleanup() error {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupLimit)
	defer cancel()

	c.step("removing the container, volume and image")
	_, _ = c.query(ctx, "rm", "--force", c.name, c.helper())
	_, _ = c.query(ctx, "volume", "rm", "--force", c.name)
	_, _ = c.query(ctx, "image", "rm", "--force", c.name)

	return errors.Join(
		c.assertGone(ctx, "container", c.name),
		c.assertGone(ctx, "container", c.helper()),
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
