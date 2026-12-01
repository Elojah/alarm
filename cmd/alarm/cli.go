package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spf13/pflag"
)

// Exit statuses, as grep and diff use them. main makes a signal's 128 plus its number.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// env is where a command reads and writes, and how signals reach it.
type env struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	// report receives each time a report is asked for, by SIGUSR1.
	report <-chan struct{}
	// reload, if not nil, returns a channel receiving each SIGHUP from then on. Until it is called, SIGHUP stops the
	// command as SIGTERM does.
	reload func() <-chan struct{}
}

// command is a subcommand.
type command struct {
	name string
	// operands follow [OPTION]... in the synopsis.
	operands string
	// summary is the command's line in alarm --help, about what follows its synopsis in its own.
	summary string
	about   string
	// define defines the command's own flags on fs, and returns its body, called with the operands once they are
	// parsed. It returns a *usageError for a flag's value it rejects.
	define func(fs *pflag.FlagSet, s *session) func(ctx context.Context, operands []string) error
}

// usageError is a mistake on the command line, for which a command exits with exitUsage.
type usageError struct {
	msg string
}

// session is one run of a command: its env, and how it went.
type session struct {
	env

	// name starts every diagnostic, such as "alarm ring".
	name string
	// start is when the command started: a duration given for a time is from then.
	start time.Time

	failed atomic.Bool
	// mu keeps each diagnostic on its own line.
	mu sync.Mutex
}

// commands are the subcommands, in the order alarm --help lists them.
var commands = []command{ringCommand, listCommand}

func (e *usageError) Error() string {
	return e.msg
}

// run runs the command args names with the rest of args, and returns the exit status.
func run(ctx context.Context, args []string, e env) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(e.stderr, "alarm: missing command\nTry 'alarm --help' for more information.\n")

		return exitUsage
	}
	switch args[0] {
	case "-h", "--help":
		writeUsage(e.stdout)

		return exitOK
	case "help":
		if len(args) == 1 {
			writeUsage(e.stdout)

			return exitOK
		}
		args = []string{args[1], "--help"}
	case "--version":
		_, _ = fmt.Fprintln(e.stdout, "alarm", version())

		return exitOK
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == args[0] })
	if i < 0 {
		_, _ = fmt.Fprintf(e.stderr, "alarm: unknown command %q\nTry 'alarm --help' for more information.\n", args[0])

		return exitUsage
	}

	return commands[i].run(ctx, args[1:], e)
}

// writeUsage writes alarm --help to w.
func writeUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: alarm COMMAND [OPTION]...
Wait for each time of a schedule, or list its times.

Commands:
`)
	for _, c := range commands {
		_, _ = fmt.Fprintf(w, "  %-6s%s\n", c.name, c.summary)
	}
	_, _ = fmt.Fprint(w, `
A schedule is --every D, an RFC 5545 recurrence set given line by line with -r or in a FILE with -f,
or, for ring, times read one per line from the FILEs named or standard input. Exit status is 0 on
success, 1 once something failed, 2 for a mistake on the command line.

Run 'alarm COMMAND --help' for a command's options.
`)
}

// version returns the module's version, "(devel)" when built from a working tree.
func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "(unknown)"
	}

	return info.Main.Version
}

// usagef returns a *usageError.
func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// run parses args as c's flags and operands, calls c's body, and returns the exit status.
func (c *command) run(ctx context.Context, args []string, e env) int {
	s := &session{env: e, name: "alarm " + c.name, start: time.Now()}
	fs := pflag.NewFlagSet(s.name, pflag.ContinueOnError)
	fs.SortFlags = false
	fs.Usage = func() {} // run writes the help itself, to stdout, or the error to stderr.
	body := c.define(fs, s)
	help := fs.BoolP("help", "h", false, "write this help and exit")
	err := fs.Parse(args)
	switch {
	case err != nil:
		return s.usage(err)
	case *help:
		_, _ = fmt.Fprintf(e.stdout, "Usage: alarm %s [OPTION]... %s\n%s\n\nOptions:\n%s", c.name, c.operands, c.about, fs.FlagUsages())

		return exitOK
	}

	err = body(ctx, fs.Args())
	if usage := (*usageError)(nil); errors.As(err, &usage) {
		return s.usage(err)
	}
	switch {
	case err != nil:
		s.warnf("%v", err)

		return exitFailure
	case s.failed.Load():
		return exitFailure
	default:
		return exitOK
	}
}

// logf writes a diagnostic to stderr.
func (s *session) logf(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = fmt.Fprintf(s.stderr, s.name+": "+format+"\n", args...)
}

// warnf writes a diagnostic to stderr, and makes the command exit with exitFailure.
func (s *session) warnf(format string, args ...any) {
	s.failed.Store(true)
	s.logf(format, args...)
}

// usage writes err to stderr with a pointer to --help, and returns exitUsage.
func (s *session) usage(err error) int {
	s.logf("%v\nTry '%s --help' for more information.", err, s.name)

	return exitUsage
}
