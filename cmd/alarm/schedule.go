package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/elojah/rrule"
	"github.com/spf13/pflag"
)

// errTime is a time parseTime refuses.
var errTime = errors.New("want RFC 3339, Unix seconds, or a duration such as 90s")

// schedule is where a command's times come from: --every, --rule or --file, or else, for ring, times read from FILEs
// or standard input.
type schedule struct {
	every time.Duration
	rules []string
	file  string
	until string
	// end is --until's time, zero for none.
	end time.Time
}

// formatter writes times as --format and --utc say.
type formatter struct {
	format string
	utc    bool
}

// define defines --every, --rule, --file and --until.
func (sc *schedule) define(fs *pflag.FlagSet) {
	fs.DurationVar(&sc.every, "every", 0, "a time every `D`, such as 1m, at whole multiples of D: each whole minute for 1m")
	fs.StringArrayVarP(&sc.rules, "rule", "r", nil, "a `LINE` of an RFC 5545 recurrence set, such as RRULE:FREQ=DAILY;BYHOUR=9, "+
		"or FREQ=DAILY alone;\nrepeatable. Without DTSTART, the set starts now. Floating times are local, as cron's")
	fs.StringVarP(&sc.file, "file", "f", "", "read the recurrence set's lines from `FILE`, as -r takes them")
	fs.StringVar(&sc.until, "until", "", "end the schedule before `TIME`")
}

// check checks the flags, and returns whether a schedule was given.
func (sc *schedule) check(fs *pflag.FlagSet, start time.Time) (bool, error) {
	given := 0
	for _, name := range []string{"every", "rule", "file"} {
		if fs.Changed(name) {
			given++
		}
	}
	switch {
	case given > 1:
		return false, usagef("--every, --rule and --file exclude each other")
	case fs.Changed("every") && sc.every <= 0:
		return false, usagef("invalid period %s: want more than 0", sc.every)
	case fs.Changed("file") && sc.file == "":
		return false, usagef("empty file name")
	}
	if sc.until != "" {
		end, err := parseTime(sc.until, start)
		if err != nil {
			return false, usagef("invalid --until %q: %v", sc.until, err)
		}
		sc.end = end
	}
	if fs.Changed("rule") {
		// Parsed once now, so that a mistake in a rule is one on the command line.
		if _, err := sc.set(start); err != nil {
			return false, &usageError{msg: err.Error()}
		}
	}

	return given > 0, nil
}

// times returns the schedule's times at or after from and before --until, from --every, --rule or --file.
func (sc *schedule) times(from time.Time) (iter.Seq[time.Time], error) {
	if sc.every > 0 {
		return every(sc.every, from, sc.end), nil
	}
	set, err := sc.set(from)
	if err != nil {
		return nil, err
	}

	return set.Between(from, sc.end), nil
}

// set reads the recurrence set of --rule or --file. A set without DTSTART starts at now, to the second.
func (sc *schedule) set(now time.Time) (rrule.Set, error) {
	lines := sc.rules
	if sc.file != "" {
		text, err := os.ReadFile(sc.file)
		if err != nil {
			return rrule.Set{}, err
		}
		lines = strings.Split(strings.TrimRight(string(text), "\r\n"), "\n")
	}
	var b strings.Builder
	start := true
	for _, line := range lines {
		switch {
		case strings.TrimSpace(line) == "":
			continue
		case line[0] == ' ' || line[0] == '\t': // Folded: the rest of the line before.
		case !strings.Contains(line, ":"): // A rule alone.
			line = "RRULE:" + line
		default:
			name, _, _ := strings.Cut(line, ":")
			name, _, _ = strings.Cut(name, ";")
			if strings.EqualFold(name, "DTSTART") {
				start = false
			}
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	// Last, so that ParseSet's line numbers are the user's. Floating, so in WithLocation's location: local.
	if start {
		b.WriteString("DTSTART:" + now.Format("20060102T150405"))
	}
	set, err := rrule.ParseSet(b.String(), rrule.WithLocation(time.Local)) //nolint:gosmopolitan // Floating times are local, as cron's.
	if err != nil && sc.file != "" {
		err = fmt.Errorf("%s: %w", sc.file, err)
	}

	return set, err
}

// every returns the multiples of d at or after from and before end, unless end is zero.
func every(d time.Duration, from, end time.Time) iter.Seq[time.Time] {
	return func(yield func(time.Time) bool) {
		// Truncate rounds down since the zero time, a whole number of days before any day, so 1m gives whole minutes.
		at := from.Truncate(d)
		if at.Before(from) {
			at = at.Add(d)
		}
		for ; end.IsZero() || at.Before(end); at = at.Add(d) {
			if !yield(at) {
				return
			}
		}
	}
}

// read returns the times of the inputs named, standard input for "-" or none, one per line, until one at or after
// --until. A goroutine reads them, so that a read blocked on a pipe never keeps Ring from stopping: it ends once
// ctx is done. A line that is not a time is reported, and skipped.
func (sc *schedule) read(ctx context.Context, s *session, inputs []string) iter.Seq[time.Time] {
	if len(inputs) == 0 {
		inputs = []string{"-"}
	}
	ch := make(chan time.Time)
	go func() {
		defer close(ch)
		for _, name := range inputs {
			if !s.readInput(ctx, name, ch) {
				return
			}
		}
	}()

	return func(yield func(time.Time) bool) {
		for {
			select {
			case at, ok := <-ch:
				if !ok || (!sc.end.IsZero() && !at.Before(sc.end)) || !yield(at) {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}
}

// readInput sends each time of the input name on ch. It returns false once ctx is done.
func (s *session) readInput(ctx context.Context, name string, ch chan<- time.Time) bool {
	r := s.stdin
	if name == "-" {
		name = "standard input"
	} else {
		f, err := os.Open(name) //nolint:gosec // Reading the files named on the command line is the point.
		if err != nil {
			s.warnf("%v", err)

			return true
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	lines := bufio.NewScanner(r)
	for n := 1; lines.Scan(); n++ {
		line := strings.TrimSpace(lines.Text())
		if line == "" {
			continue
		}
		at, err := parseTime(line, s.start)
		if err != nil {
			s.warnf("%s:%d: invalid time %q: %v", name, n, line, err)

			continue
		}
		select {
		case ch <- at:
		case <-ctx.Done():
			return false
		}
	}
	// Interrupted, which main reports.
	if err := lines.Err(); err != nil && ctx.Err() == nil {
		s.warnf("%s: %v", name, err)
	}

	return ctx.Err() == nil
}

// parseTime reads s as an RFC 3339 time, Unix seconds with an optional fraction, or a duration from start, such as
// 90s, so that durations read one by one never add up lateness.
func parseTime(s string, start time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(s); err == nil {
		return start.Add(d), nil
	}
	if at, ok := parseUnix(s); ok {
		return at, nil
	}
	if at, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return at, nil
	}

	return time.Time{}, errTime
}

// parseUnix reads s as Unix seconds, such as 1767225600 or -0.5, to the nanosecond.
func parseUnix(s string) (time.Time, bool) {
	digits, negative := strings.CutPrefix(s, "-")
	whole, fraction, dotted := strings.Cut(digits, ".")
	if whole == "" || len(fraction) > 9 || (dotted && fraction == "") ||
		strings.TrimLeft(whole+fraction, "0123456789") != "" {
		return time.Time{}, false
	}
	sec, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	ns, _ := strconv.ParseInt((fraction + "000000000")[:9], 10, 64) // Digits only, checked above.
	if negative {
		// time.Unix takes a negative ns, and carries it.
		sec, ns = -sec, -ns
	}

	return time.Unix(sec, ns), true
}

// define defines --format and --utc.
func (f *formatter) define(fs *pflag.FlagSet) {
	fs.StringVar(&f.format, "format", "rfc3339", "write times as `FMT`: rfc3339, such as 2026-12-01T09:00:00+01:00,\nor unix, seconds such as 1764576000")
	fs.BoolVarP(&f.utc, "utc", "u", false, "write times in UTC, rather than in their own zone")
}

// check checks --format.
func (f *formatter) check() error {
	if f.format != "rfc3339" && f.format != "unix" {
		return usagef("invalid format %q: want rfc3339 or unix", f.format)
	}

	return nil
}

// append appends at to b, with a newline.
func (f *formatter) append(b []byte, at time.Time) []byte {
	if f.utc {
		at = at.UTC()
	}
	if f.format == "rfc3339" {
		return append(at.AppendFormat(b, time.RFC3339Nano), '\n')
	}
	sec, ns := at.Unix(), int64(at.Nanosecond())
	// Unix rounds down: -0.5 is -1 plus 0.5.
	if sec < 0 && ns > 0 {
		sec, ns = sec+1, int64(time.Second)-ns
		if sec == 0 {
			b = append(b, '-')
		}
	}
	b = strconv.AppendInt(b, sec, 10)
	if ns > 0 {
		// The 1 keeps the leading zeros, and becomes the point. A digit of the fraction is not 0, so TrimRight stops
		// within it.
		dot := len(b)
		b = strconv.AppendInt(b, int64(time.Second)+ns, 10)
		b[dot] = '.'
		b = b[:dot+len(bytes.TrimRight(b[dot:], "0"))]
	}

	return append(b, '\n')
}
