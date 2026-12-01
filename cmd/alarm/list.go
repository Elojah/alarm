package main

import (
	"bufio"
	"context"
	"errors"
	"syscall"

	"github.com/spf13/pflag"
)

var listCommand = command{
	name:    "list",
	summary: "write the times of a schedule, without waiting",
	about: `Write the times of a schedule given by --every, --rule or --file, from --from on, without
waiting for them: what ring would fire, such as to check a rule.`,
	define: defineList,
}

// listOptions are list's flags.
type listOptions struct {
	schedule
	formatter

	from  string
	count int
}

func defineList(fs *pflag.FlagSet, s *session) func(context.Context, []string) error {
	var o listOptions
	o.schedule.define(fs)
	fs.StringVar(&o.from, "from", "", "start at `TIME`, rather than now")
	fs.IntVarP(&o.count, "count", "n", 10, "write the first `N` times; 0 for all, which may be endless")
	o.formatter.define(fs)

	return func(_ context.Context, operands []string) error { return o.run(s, fs, operands) }
}

// run writes the times.
func (o *listOptions) run(s *session, fs *pflag.FlagSet, operands []string) error {
	if err := o.formatter.check(); err != nil {
		return err
	}
	if o.count < 0 {
		return usagef("invalid count %d: want 0, all, or more", o.count)
	}
	if len(operands) > 0 {
		return usagef("unexpected operand %q", operands[0])
	}
	from := s.start
	if o.from != "" {
		var err error
		if from, err = parseTime(o.from, s.start); err != nil {
			return usagef("invalid --from %q: %v", o.from, err)
		}
	}
	scheduled, err := o.schedule.check(fs, from)
	switch {
	case err != nil:
		return err
	case !scheduled:
		return usagef("missing schedule: --every, --rule or --file")
	}
	times, err := o.times(from)
	if err != nil {
		return err
	}

	w := bufio.NewWriter(s.stdout)
	var buf []byte
	n := 0
	for at := range times {
		buf = o.append(buf[:0], at)
		// A bufio.Writer keeps its error for Flush.
		if _, err := w.Write(buf); err != nil {
			break
		}
		if n++; n == o.count {
			break
		}
	}
	err = w.Flush()
	// The reader stopped, as head does, which is no failure.
	if errors.Is(err, syscall.EPIPE) {
		return nil
	}

	return err
}
