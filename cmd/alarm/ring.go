package main

import (
	"context"
	"errors"
	"iter"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/elojah/alarm"
	"github.com/elojah/alarm/holder"
	"github.com/elojah/alarm/middleware"
	"github.com/spf13/pflag"
)

var ringCommand = command{
	name:     "ring",
	operands: "[FILE]...",
	summary:  "wait for each time of a schedule, then write it or run a command",
	about: `Wait for each time of a schedule, then write it to standard output, or run a command.
Without --every, --rule or --file, times are read from the FILEs, or standard input, one per
line: RFC 3339, Unix seconds, or a duration from the start, such as 90s. A line that is not
a time is reported and skipped, and the exit status is then 1.

Each time is waited for itself, so lateness never adds up, and one passed fires at once:
--max-delay drops those passed by more than D, and --coalesce fires only the latest of them.
A command runs in turn with the times, so one that overruns delays those after it.

SIGUSR1 writes the counts to standard error. SIGHUP reads --file again, and the schedule goes
on from now with what it holds, or as it was if the file is wrong.`,
	define: defineRing,
}

// ringOptions are ring's flags.
type ringOptions struct {
	schedule
	formatter

	exec     string
	count    int
	spin     time.Duration
	maxDelay time.Duration
	coalesce time.Duration
	poll     time.Duration
	stats    bool
}

// ringer fires the times of a ring command, in its Ring's goroutine.
type ringer struct {
	s *session
	o *ringOptions
	a *alarm.Alarm
	// buf holds the time written, reused, so that writing one allocates nothing.
	buf []byte
	// environ is the commands' environment, ALARM_TIME aside.
	environ []string

	fired   atomic.Uint64
	dropped atomic.Uint64
}

func defineRing(fs *pflag.FlagSet, s *session) func(context.Context, []string) error {
	var o ringOptions
	o.schedule.define(fs)
	fs.StringVarP(&o.exec, "exec", "e", "", "run `CMD` with sh -c at each time, rather than write it: the time is $1, and $ALARM_TIME")
	fs.IntVarP(&o.count, "count", "n", 0, "stop after `N` times")
	o.formatter.define(fs)
	fs.DurationVar(&o.spin, "spin", 0, "busy-wait the last `D` before each time, such as 1ms, to fire to the microsecond\nrather than the millisecond, at the cost of a core")
	fs.DurationVar(&o.maxDelay, "max-delay", 0, "drop a time passed by more than `D`, rather than fire it late")
	fs.DurationVar(&o.coalesce, "coalesce", 0, "of a run of times passed by more than `D`, fire only the latest")
	fs.DurationVar(&o.poll, "poll", time.Minute, "read the clock at least every `D` while waiting, so that a clock step or a\nsuspend shows; 0 for never")
	fs.BoolVar(&o.stats, "stats", false, "write to standard error how many times fired and were dropped, at exit")

	return func(ctx context.Context, operands []string) error { return o.run(ctx, s, fs, operands) }
}

// run rings the schedule, until it ends, --count, or ctx is done.
func (o *ringOptions) run(ctx context.Context, s *session, fs *pflag.FlagSet, operands []string) error {
	scheduled, err := o.check(fs, s.start)
	if err != nil {
		return err
	}
	if scheduled && len(operands) > 0 {
		return usagef("unexpected operand %q: times come from --every, --rule or --file", operands[0])
	}
	var times iter.Seq[time.Time]
	if scheduled {
		if times, err = o.times(time.Now()); err != nil {
			return err
		}
	} else {
		// Ended once Ring returns, should it stop before the inputs do.
		read, cancel := context.WithCancel(ctx)
		defer cancel()
		times = o.read(read, s, operands)
	}

	r := &ringer{s: s, o: o, environ: os.Environ()}
	r.a = alarm.New(
		alarm.WithHolder(holder.NewSpin(o.spin)),
		alarm.WithMiddleware(middleware.MaxDelay(o.maxDelay, r.drop)),
		alarm.WithCoalesce(o.coalesce, r.drop),
		alarm.WithPoll(o.poll),
	)
	var reload <-chan struct{}
	if o.file != "" && s.reload != nil {
		reload = s.reload()
	}
	done := make(chan struct{})
	var watcher sync.WaitGroup
	watcher.Go(func() { r.watch(done, reload) })

	err = r.a.Ring(ctx, times, r.fire)
	close(done)
	watcher.Wait()
	if o.stats {
		r.writeStats()
	}
	// Ended, --count reached or a write failed, or stopped by a signal, which main reports.
	if err == nil || errors.Is(err, alarm.ErrClosed) || ctx.Err() != nil {
		return nil
	}

	return err
}

// check checks the flags, and returns whether a schedule was given.
func (o *ringOptions) check(fs *pflag.FlagSet, start time.Time) (bool, error) {
	if err := o.formatter.check(); err != nil {
		return false, err
	}
	for _, d := range []struct {
		name  string
		value time.Duration
	}{{"spin", o.spin}, {"max-delay", o.maxDelay}, {"coalesce", o.coalesce}, {"poll", o.poll}} {
		if d.value < 0 {
			return false, usagef("invalid --%s %s: want 0 or more", d.name, d.value)
		}
	}
	if o.count < 0 {
		return false, usagef("invalid count %d: want 0, no limit, or more", o.count)
	}

	return o.schedule.check(fs, start)
}

// fire writes at, or runs the command with it, then Closes the alarm once --count times fired.
func (r *ringer) fire(ctx context.Context, at time.Time) {
	r.buf = r.o.append(r.buf[:0], at)
	if r.o.exec != "" {
		r.run(ctx)
	} else if _, err := r.s.stdout.Write(r.buf); err != nil {
		_ = r.a.Close()
		// The reader stopped, as head does, which is no failure.
		if !errors.Is(err, syscall.EPIPE) {
			r.s.warnf("standard output: %v", err)
		}

		return
	}
	if n := r.fired.Add(1); r.o.count > 0 && n >= uint64(r.o.count) {
		_ = r.a.Close()
	}
}

// run runs the command with the time in buf. A failure is reported, and the next time runs it again.
func (r *ringer) run(ctx context.Context) {
	at := string(r.buf[:len(r.buf)-1])
	// Not killed on a signal: one from the terminal reaches it too, and it may finish what it does.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), "sh", "-c", r.o.exec, "alarm", at) //nolint:gosec // Running the command given is the point.
	cmd.Env = append(slices.Clip(r.environ), "ALARM_TIME="+at)
	cmd.Stdout = r.s.stdout
	cmd.Stderr = r.s.stderr
	if err := cmd.Run(); err != nil {
		r.s.warnf("'%s': %v", r.o.exec, err)
	}
}

// drop counts a time --max-delay or --coalesce dropped.
func (r *ringer) drop(context.Context, time.Time, time.Duration) {
	r.dropped.Add(1)
}

// watch writes the counts each time a report is asked for, and reads --file again on each reload, until done closes.
func (r *ringer) watch(done <-chan struct{}, reload <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case <-r.s.report:
			r.writeStats()
		case <-reload:
			now := time.Now()
			times, err := r.o.times(now)
			if err != nil {
				r.s.warnf("%v; the schedule is kept", err)

				continue
			}
			r.a.Reset(times)
		}
	}
}

// writeStats writes to stderr how many times fired and were dropped.
func (r *ringer) writeStats() {
	r.s.logf("fired %d, dropped %d", r.fired.Load(), r.dropped.Load())
}
