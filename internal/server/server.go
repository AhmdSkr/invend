// Package server runs Invend's HTTP server. It owns no routes: those arrive as
// a handler.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"
)

// Without these limits a single slow or idle client can hold a connection
// open forever, which on one small machine is all it takes to exhaust it.
const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
)

// How a shutdown is paced, measured from the first signal. A request gets
// until shutdownForceAfter to finish on its own, and cancelled handlers get
// handlerExitWait after that. With the 1 second main allows for closing the
// database, the worst case is 29 seconds, under the 30 that the container
// runtime and service manager allow before killing the process, which would
// lose the final log lines.
const (
	shutdownWarnAfter  = 10 * time.Second
	shutdownForceAfter = 25 * time.Second
	handlerExitWait    = 3 * time.Second
)

// Why a shutdown stopped waiting and forced its way out.
var (
	errShutdownTimeout = errors.New("timeout")
	errSecondSignal    = errors.New("second signal")
)

// Server is the HTTP server plus what a staged shutdown needs to see and stop
// its requests. The http.Server stays private so that Run is the only way to
// start or stop it, and no caller can skip the stages.
type Server struct {
	http           *http.Server
	logger         *slog.Logger
	requests       *inFlight
	cancelRequests context.CancelFunc
}

// Stopped says how a shutdown ended. Run returns it only after handlers have
// stopped or been given up on, so the caller can then close whatever handlers
// depend on and report the shutdown as complete.
type Stopped struct {
	Began  time.Time
	Forced bool
}

// New wraps handler in the middleware and limits every request gets.
//
// Requests run on a context of their own that only a forced stop cancels: the
// first signal must leave running requests alone so they can finish.
func New(handler http.Handler, logger *slog.Logger) *Server {
	requests := newInFlight()
	requestCtx, cancelRequests := context.WithCancel(context.Background())

	return &Server{
		http: &http.Server{
			// track is outermost so a request stays running until its log line is
			// written, which keeps that line ahead of the end of a shutdown.
			// recoverPanics is innermost so logRequests records the 500 it answers.
			Handler:           Chain(handler, requests.track, logRequests(logger), recoverPanics(logger)),
			BaseContext:       func(net.Listener) context.Context { return requestCtx },
			ReadHeaderTimeout: readHeaderTimeout,
			ReadTimeout:       readTimeout,
			WriteTimeout:      writeTimeout,
			IdleTimeout:       idleTimeout,
			// net/http reports its own problems here, and they belong in the
			// same stream as everything else the server logs.
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelError),
		},
		logger:         logger,
		requests:       requests,
		cancelRequests: cancelRequests,
	}
}

// Run serves on listener, which it closes, until a signal arrives on stop, then
// shuts down in stages. A second signal skips the remaining stages and cuts
// running requests off at once. The caller binds the listener and owns stop, so
// a test can run all of this without a port or a real signal.
func (s *Server) Run(listener net.Listener, stop <-chan os.Signal) (Stopped, error) {
	defer s.cancelRequests()

	s.logger.Info("listening", "addr", listener.Addr().String())

	errs := make(chan error, 1)
	go func() { errs <- s.http.Serve(listener) }()

	select {
	case err := <-errs:
		return Stopped{}, fmt.Errorf("serve: %w", err)
	case sig := <-stop:
		stopped, err := s.shutdown(sig, stop)
		// A stop right after the start can beat Serve to the listener, which
		// Serve then closes itself, so it has to finish before the port is free.
		<-errs
		return stopped, err
	}
}

// shutdown stops accepting connections and returns as soon as running requests
// finish. Requests that outlast shutdownWarnAfter are named in the log, and
// any still running at shutdownForceAfter, or at the next signal, are cut off.
func (s *Server) shutdown(sig os.Signal, stop <-chan os.Signal) (Stopped, error) {
	began := time.Now()
	s.logger.Info("shutdown started", "signal", sig.String()+" signal received", "in_flight", s.requests.count())

	// Draining ends when this context does, which is either the deadline or a
	// second signal. The cause says which, for the log.
	interruptible, interrupt := context.WithCancelCause(context.Background())
	defer interrupt(nil)
	ctx, cancel := context.WithTimeoutCause(interruptible, shutdownForceAfter, errShutdownTimeout)
	defer cancel()

	warn := time.AfterFunc(shutdownWarnAfter, s.warnStuck)
	defer warn.Stop()

	go func() {
		select {
		case <-stop:
			interrupt(errSecondSignal)
		case <-ctx.Done():
		}
	}()

	err := s.http.Shutdown(ctx)
	switch {
	case err == nil:
		return Stopped{Began: began}, nil
	case ctx.Err() == nil:
		return Stopped{}, fmt.Errorf("shut down: %w", err)
	}
	s.forceStop(context.Cause(ctx).Error())
	return Stopped{Began: began, Forced: true}, nil
}

// warnStuck names the requests holding a shutdown up.
func (s *Server) warnStuck() {
	running := s.requests.snapshot()
	s.logger.Warn("shutdown is taking longer than usual", "in_flight", len(running))
	s.logRunning("request still running", running)
}

// forceStop cuts off whatever is still running, then gives handlers a moment
// to return, because Close drops their connections without waiting for them.
// The connections are dropped before the requests are cancelled, so that a
// handler returning at once can't still send what looks like a whole response.
// The requests are listed first: handlers that obey the cancellation disappear
// from the registry at once, but they were still cut off.
func (s *Server) forceStop(reason string) {
	cutOff := s.requests.snapshot()
	if err := s.http.Close(); err != nil {
		s.logger.Error("close server", "error", err)
	}
	s.cancelRequests()
	s.logger.Warn("forcing shutdown", "reason", reason, "cut_off", len(cutOff))
	s.logRunning("request cut off", cutOff)
	s.requests.wait(time.After(handlerExitWait))
}

func (s *Server) logRunning(msg string, requests []runningRequest) {
	for _, req := range requests {
		s.logger.Warn(msg, "method", req.method, "path", req.path, "running", time.Since(req.started))
	}
}
