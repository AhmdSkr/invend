// Command invend runs the Invend inventory server. With no arguments it
// serves; the subcommands are version and healthcheck.
package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"github.com/AhmdSkr/invend/internal/config"
	"github.com/AhmdSkr/invend/internal/server"
	"github.com/AhmdSkr/invend/internal/web"
)

// buildVersion is set at build time for images, which are built without the git
// history the Go toolchain would otherwise read the version from.
var buildVersion string

// healthcheckTimeout is short because the container runtime is waiting on the
// answer, and a server that takes longer than this is not healthy anyway.
const healthcheckTimeout = 3 * time.Second

func main() {
	// This channel stays registered until the process exits, so a repeated
	// signal is always received here rather than killing the process before
	// it has logged how the shutdown ended. It has room for both signals that
	// matter because signal.Notify drops what it can't deliver at once.
	stop := make(chan os.Signal, 2)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	os.Exit(run(stop, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// run dispatches to a command and returns the process exit code. It takes its
// surroundings as arguments so every path can be tested without exiting.
func run(stop <-chan os.Signal, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return serve(stop, getenv, stdout, stderr)
	}

	var err error
	switch {
	case len(args) > 1:
		err = fmt.Errorf("unexpected argument %q", args[1])
	case args[0] == "version":
		info, ok := debug.ReadBuildInfo()
		_, err = fmt.Fprintln(stdout, versionLine(info, ok))
	case args[0] == "healthcheck":
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		err = healthcheck(ctx, getenv, healthcheckTimeout)
	default:
		err = fmt.Errorf("unknown command %q: run invend with no arguments to serve, or use version or healthcheck", args[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "invend: %v\n", err)
		return 1
	}
	return 0
}

// serve binds the configured address and runs the server until stop ends it. A
// bad setting goes to stderr because no logger exists yet; after that, failures
// go through the logger so they land in the same stream, and format, as every
// other line.
func serve(stop <-chan os.Signal, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "invend: %v\n", err)
		return 1
	}

	logger := newLogger(cfg.LogFormat, stdout)
	listener, err := net.Listen("tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		logger.Error("server failed", "error", fmt.Errorf("start server: %w", err))
		return 1
	}

	stopped, err := server.New(web.Routes(), logger).Run(listener, stop)
	if err != nil {
		logger.Error("server failed", "error", err)
		return 1
	}
	return reportStop(logger, stopped)
}

// reportStop logs the end of a shutdown and returns the exit code. It runs
// after Run returns, so its total includes anything closed on the way out.
// A forced stop exits 1 because requests were cut off, and supervisors should
// see that.
func reportStop(logger *slog.Logger, stopped server.Stopped) int {
	outcome, code := "clean", 0
	if stopped.Forced {
		outcome, code = "forced", 1
	}
	logger.Info("shutdown complete", "duration", time.Since(stopped.Began), "outcome", outcome)
	return code
}

func newLogger(format string, w io.Writer) *slog.Logger {
	if format == config.LogFormatJSON {
		return slog.New(slog.NewJSONHandler(w, nil))
	}
	return slog.New(slog.NewTextHandler(w, nil))
}

// versionLine formats the build's version. It reads what the Go toolchain
// stamped into the binary, so there is no version constant to forget to bump.
func versionLine(info *debug.BuildInfo, ok bool) string {
	if !ok {
		return "invend unknown"
	}
	version := cmp.Or(buildVersion, info.Main.Version)
	if version == "" {
		version = "(devel)"
	}
	return fmt.Sprintf("invend %s %s", version, info.GoVersion)
}

// healthcheck asks the running server whether it is healthy. It exists because
// the container image has no shell or curl to do the same.
func healthcheck(ctx context.Context, getenv func(string) string, timeout time.Duration) error {
	cfg, err := config.LoadAddress(getenv)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL(cfg), nil)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	client := http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: server answered %s", resp.Status)
	}
	return nil
}

// healthURL is where the server configured by cfg answers. An unspecified
// address such as 0.0.0.0 means every interface, which is something to listen
// on but not to call, so the check goes through loopback, one of those
// interfaces.
func healthURL(cfg config.Config) string {
	host := cfg.Host
	if net.ParseIP(host).IsUnspecified() {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(cfg.Port)) + "/health"
}
