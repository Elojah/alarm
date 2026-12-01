// Command alarm puts package alarm on the command line. ring waits for each time of a schedule, then writes it to
// standard output or runs a command, and list writes a schedule's times without waiting.
//
// A schedule is --every D, an RFC 5545 recurrence set given line by line with -r or in a file with -f, or else times
// read from the FILEs named or standard input, one per line. It exits with 0, 1 once something failed, or 2 for a
// mistake on the command line. SIGUSR1 asks ring for its counts now, and SIGHUP makes it read its -f again. SIGINT or
// SIGTERM, or SIGHUP without -f, stops it once the command it runs returns, then the process dies of that signal.
package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
)

// signalError is ctx's cause once a signal stops the command.
type signalError struct {
	sig syscall.Signal
}

// relay turns signals into requests: a report on each SIGUSR1, and a reload on each SIGHUP once reloading.
type relay struct {
	report chan struct{}
	reload chan struct{}
	// reloading is set once a command watches reload: SIGHUP stops the others, as a closed terminal should.
	reloading atomic.Bool
}

func (e *signalError) Error() string {
	return e.sig.String()
}

func main() {
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGUSR1)
	r := &relay{report: make(chan struct{}, 1), reload: make(chan struct{}, 1)}
	go r.run(signals, cancel)

	code := run(ctx, os.Args[1:], env{
		stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, report: r.report,
		reload: func() <-chan struct{} {
			r.reloading.Store(true)

			return r.reload
		},
	})

	var signalled *signalError
	if errors.As(context.Cause(ctx), &signalled) {
		// Dying of the signal, as run left it to its default, tells a calling shell the user interrupted it, so that a
		// loop stops. The exit status is the fallback.
		_ = syscall.Kill(syscall.Getpid(), signalled.sig)
		code = 128 + int(signalled.sig)
	}
	os.Exit(code)
}

// run relays signals until signals closes. It cancels with the first SIGINT, SIGTERM, or SIGHUP while not reloading,
// after which the next one kills, in case finishing up hangs.
func (r *relay) run(signals <-chan os.Signal, cancel context.CancelCauseFunc) {
	for sig := range signals {
		s, ok := sig.(syscall.Signal)
		if !ok {
			continue
		}
		var requests chan struct{}
		switch {
		case s == syscall.SIGUSR1:
			requests = r.report
		case s == syscall.SIGHUP && r.reloading.Load():
			requests = r.reload
		default:
			signal.Reset(syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			cancel(&signalError{sig: s})

			continue
		}
		select {
		case requests <- struct{}{}:
		default: // One is already pending.
		}
	}
}
