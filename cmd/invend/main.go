// Command invend runs the Invend inventory server. With no arguments it
// serves; the subcommands are version, healthcheck, backup, restore,
// reset-key and check-ledger.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // so time zone names resolve on a system without the database

	"github.com/AhmdSkr/invend/internal/api"
	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/config"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/server"
	"github.com/AhmdSkr/invend/internal/web"
)

// buildVersion is set at build time for images, which are built without the git
// history the Go toolchain would otherwise read the version from.
var buildVersion string

// healthcheckTimeout is short because the container runtime is waiting on the
// answer, and a server that takes longer than this is not healthy anyway.
const healthcheckTimeout = 3 * time.Second

// closeLimit bounds closing the database on the way out. The shutdown may
// already have taken 28 of the 30 seconds the supervisor allows before it
// kills the process, and a close that hangs must not cost the final log lines.
const closeLimit = time.Second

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
	case args[0] == "backup" || args[0] == "restore":
		err = storage(stop, args, getenv, stdout)
	case len(args) > 1:
		err = fmt.Errorf("unexpected argument %q", args[1])
	case args[0] == "version":
		info, ok := debug.ReadBuildInfo()
		_, err = fmt.Fprintln(stdout, versionLine(info, ok))
	case args[0] == "healthcheck":
		ctx, cancel := untilStopped(stop)
		defer cancel()
		err = healthcheck(ctx, getenv, healthcheckTimeout)
	case args[0] == "reset-key":
		ctx, cancel := untilStopped(stop)
		defer cancel()
		err = resetKey(ctx, getenv, stdout)
	case args[0] == "check-ledger":
		ctx, cancel := untilStopped(stop)
		defer cancel()
		err = checkLedger(ctx, getenv, stdout)
	default:
		err = fmt.Errorf("unknown command %q: run invend with no arguments to serve, "+
			"or use version, healthcheck, backup, restore, reset-key or check-ledger", args[0])
	}
	if errors.Is(err, errMismatches) {
		return 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "invend: %v\n", err)
		return 1
	}
	return 0
}

// untilStopped returns a context that a signal on stop cancels, so a command
// waiting on something slow can still be interrupted.
func untilStopped(stop <-chan os.Signal) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// storage runs backup or restore on the configured database. args is the
// command followed by exactly one path.
func storage(stop <-chan os.Signal, args []string, getenv func(string) string, stdout io.Writer) error {
	switch {
	case len(args) < 2:
		return fmt.Errorf("%s needs a path", args[0])
	case len(args) > 2:
		return fmt.Errorf("unexpected argument %q", args[2])
	}
	ctx, cancel := untilStopped(stop)
	defer cancel()
	dbPath, path := config.LoadDBPath(getenv), args[1]

	if args[0] == "backup" {
		if err := db.Backup(ctx, dbPath, path); err != nil {
			return err
		}
		_, err := fmt.Fprintln(stdout, "backed up", dbPath, "to", path)
		return err
	}
	if err := db.Restore(ctx, dbPath, path, db.Migrations()); err != nil {
		return err
	}
	_, err := fmt.Fprintln(stdout, "restored", dbPath, "from", path)
	return err
}

// resetKey gives root a new key, ending every root session, and prints only
// the key, so it can be piped. It can run beside a server of the same version:
// the database is in WAL mode, nothing here takes it exclusively, and it never
// migrates, so a schema the running server does not know cannot appear under it.
func resetKey(ctx context.Context, getenv func(string) string, stdout io.Writer) error {
	dbPath := config.LoadDBPath(getenv)
	// Named here so a mistyped path reports a missing file, not SQLite's
	// "unable to open".
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("reset key: %w", err)
	}
	database, err := db.OpenCurrent(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("reset key: %w", err)
	}
	defer database.Close()

	key, err := auth.NewUsers(database).ResetRootKey(ctx)
	if errors.Is(err, auth.ErrNoRoot) {
		return errors.New("reset key: there is no root account yet; open Invend in a browser to set one up")
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, key)
	return err
}

// serve runs the server with the environment's settings and turns how it ended
// into an exit code. A bad setting goes to stderr because no logger exists yet;
// after that, everything goes through the logger so it lands in the same
// stream, and format, as every other line.
func serve(stop <-chan os.Signal, getenv func(string) string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		fmt.Fprintf(stderr, "invend: %v\n", err)
		return 1
	}
	logger := newLogger(cfg.LogFormat, stdout)

	stopped, err := runServer(cfg, logger, stop)
	if stopped == nil {
		logger.Error("server failed", "error", err)
		return 1
	}
	return reportStop(logger, *stopped, err)
}

// runServer opens the database, serves until stop ends it, and closes the
// database. It returns no Stopped if it never got as far as a shutdown; once
// it has, the error can only be from closing the database.
//
// The database opens first so that a server which cannot reach its data never
// listens and looks healthy for a moment.
func runServer(cfg config.Config, logger *slog.Logger, stop <-chan os.Signal) (stopped *server.Stopped, err error) {
	database, err := db.Open(context.Background(), cfg.DBPath)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, closeDatabase(database, closeLimit)) }()

	users, tokens := auth.NewUsers(database), auth.NewTokens(database)
	cur, items := catalog.NewCurrency(database), catalog.NewItems(database)
	purchases, sales := ledger.NewPurchases(database), ledger.NewSales(database)
	site, err := web.Routes(context.Background(), web.Options{
		Check:           database.Check,
		Users:           users,
		Sessions:        auth.NewSessions(database),
		Tokens:          tokens,
		Currency:        cur,
		Items:           items,
		Purchases:       purchases,
		Sales:           sales,
		Wastes:          ledger.NewWastes(database),
		Stocktakes:      ledger.NewStocktakes(database),
		Refunds:         ledger.NewRefunds(database),
		PurchaseReturns: ledger.NewPurchaseReturns(database),
		Audit:           audit.NewLog(database),
		TrustedProxies:  cfg.TrustedProxies,
		Logger:          logger,
	})
	if err != nil {
		return nil, err
	}
	routes := mount(site, api.Handler(api.Options{
		Users:           users,
		Tokens:          tokens,
		Items:           items,
		Currency:        cur,
		Purchases:       purchases,
		Sales:           sales,
		Refunds:         ledger.NewRefunds(database),
		PurchaseReturns: ledger.NewPurchaseReturns(database),
		Wastes:          ledger.NewWastes(database),
		Stocktakes:      ledger.NewStocktakes(database),
		Audit:           audit.NewLog(database),
		Logger:          logger,
		TrustedProxies:  cfg.TrustedProxies,
	}))

	listener, err := net.Listen("tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, fmt.Errorf("start server: %w", err)
	}

	srv := server.New(routes, logger)
	s, err := srv.Run(listener, stop)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// mount sends every path under /api/ to the API and the rest to the site, so
// the API never gets the site's pages, headers, setup redirect or
// cross-origin protection. It matches by prefix rather than through a mux,
// which would redirect a path that isn't in clean form before the API could
// answer it.
func mount(site, apiHandler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			apiHandler.ServeHTTP(w, r)
			return
		}
		site.ServeHTTP(w, r)
	})
}

// closeDatabase closes the database within limit. Close takes no context, so
// it runs on its own goroutine and is abandoned after limit; the process is
// about to exit anyway.
func closeDatabase(database io.Closer, limit time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- database.Close() }()

	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("close database: %w", err)
		}
		return nil
	case <-timer.C:
		return fmt.Errorf("close database: did not finish within %v", limit)
	}
}

// reportStop logs the end of a shutdown and returns the exit code. It runs
// after the database is closed, so its total includes everything done on the
// way out. A forced stop exits 1 because requests were cut off, and a failed
// close exits 1 because the last writes may not be safe; supervisors should
// see both.
func reportStop(logger *slog.Logger, stopped server.Stopped, closeErr error) int {
	outcome, code := "clean", 0
	switch {
	case closeErr != nil:
		logger.Error("database close failed", "error", closeErr)
		outcome, code = "failed", 1
	case stopped.Forced:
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
	// A proxy from the environment could answer in the server's place.
	client := http.Client{
		Timeout:   timeout,
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: server answered %s", resp.Status)
	}
	// Anything else answering 200 on the port is not this server.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	if string(body) != "ok" {
		return fmt.Errorf("healthcheck: server answered %q, want \"ok\"", body)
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
