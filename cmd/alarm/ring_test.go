package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// errFull is a write error other than a broken pipe.
var errFull = errors.New("disk full")

// stamped writes each line with when it was written, in a synctest bubble so when the time fired: "00:00:01Z @00:00:01".
type stamped struct {
	mu sync.Mutex
	b  strings.Builder
}

// failing fails each write with err.
type failing struct {
	err error
}

func (w *stamped) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = fmt.Fprintf(&w.b, "%s @%s\n", bytes.TrimSuffix(p, []byte("\n")), time.Now().UTC().Format("15:04:05.999"))

	return len(p), nil
}

func (w *stamped) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.b.String()
}

func (w failing) Write([]byte) (int, error) {
	return 0, w.err
}

// ringIn runs args in a synctest bubble, from 2000-01-01T00:00:00Z, with stdin, and returns the exit status, stdout
// stamped, and stderr.
func ringIn(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var (
		code   int
		stdout stamped
		stderr syncBuffer
	)
	synctest.Test(t, func(t *testing.T) {
		code = run(t.Context(), args, env{stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr})
	})

	return code, stdout.String(), stderr.String()
}

// Each time fires once due, not before nor after, and in the order given: one passed fires at once.
func TestRing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{"Every", "", []string{"--every", "1s", "-n", "3"}, "00:00:00Z @00:00:00\n00:00:01Z @00:00:01\n00:00:02Z @00:00:02\n"},
		{"Every_Grid", "", []string{"--every", "1h", "-n", "2", "--until", "2h"}, "00:00:00Z @00:00:00\n01:00:00Z @01:00:00\n"},
		{"Until", "", []string{"--every", "1s", "--until", "2.5s"}, "00:00:00Z @00:00:00\n00:00:01Z @00:00:01\n00:00:02Z @00:00:02\n"},
		{"Rule", "", []string{"-r", "FREQ=SECONDLY;INTERVAL=2", "-n", "3"}, "00:00:00Z @00:00:00\n00:00:02Z @00:00:02\n00:00:04Z @00:00:04\n"},
		{"Rule_XFreq", "", []string{"-r", "DTSTART:20000101T000000Z", "-r", "RRULE:FREQ=SECONDLY;X-FREQ=PT0.25S", "--until", "600ms"},
			"00:00:00Z @00:00:00\n00:00:00.25Z @00:00:00.25\n00:00:00.5Z @00:00:00.5\n"},
		{"Read", "1s\n\n  2.5s  \n946684803\n2000-01-01T00:00:04Z\n", nil,
			"00:00:01Z @00:00:01\n00:00:02.5Z @00:00:02.5\n00:00:03Z @00:00:03\n00:00:04Z @00:00:04\n"},
		{"Read_Passed", "2s\n1s\n3s\n", nil, "00:00:02Z @00:00:02\n00:00:01Z @00:00:02\n00:00:03Z @00:00:03\n"},
		{"Read_Until", "1s\n3s\n2s\n", []string{"--until", "3s"}, "00:00:01Z @00:00:01\n"},
		{"Read_Count", "1s\n2s\n3s\n", []string{"-n", "2"}, "00:00:01Z @00:00:01\n00:00:02Z @00:00:02\n"},
		{"Unix", "1.5s\n", []string{"--format", "unix"}, "946684801.5 @00:00:01.5\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := ringIn(t, tc.stdin, append([]string{"ring", "-u"}, tc.args...)...)
			stdout = strings.ReplaceAll(stdout, "2000-01-01T", "")
			if code != exitOK || stdout != tc.want || stderr != "" {
				t.Errorf("got %d, stdout %q, stderr %q, want %d and %q", code, stdout, stderr, exitOK, tc.want)
			}
		})
	}
}

// --max-delay drops the times passed by more than it, and --coalesce fires only the latest of them, which --stats
// counts.
func TestRing_Dropped(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		args   []string
		stdout string
		stderr string
	}{
		{"MaxDelay", []string{"--max-delay", "1.5s"}, "23:59:59Z @00:00:00\n23:59:59.75Z @00:00:00\n00:00:01Z @00:00:01\n", "alarm ring: fired 3, dropped 2\n"},
		{"Coalesce", []string{"--coalesce", "500ms"}, "23:59:59.75Z @00:00:00\n00:00:01Z @00:00:01\n", "alarm ring: fired 2, dropped 3\n"},
		{"Neither", nil, "23:59:57Z @00:00:00\n23:59:58Z @00:00:00\n23:59:59Z @00:00:00\n23:59:59.75Z @00:00:00\n00:00:01Z @00:00:01\n",
			"alarm ring: fired 5, dropped 0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := ringIn(t, "-3s\n-2s\n-1s\n-250ms\n1s\n", append([]string{"ring", "-u", "--stats"}, tc.args...)...)
			stdout = strings.NewReplacer("2000-01-01T", "", "1999-12-31T", "").Replace(stdout)
			if code != exitOK || stdout != tc.stdout || stderr != tc.stderr {
				t.Errorf("got %d, stdout %q, stderr %q, want %d, %q and %q", code, stdout, stderr, exitOK, tc.stdout, tc.stderr)
			}
		})
	}
}

// A line that is not a time, or an input that does not open, is reported, and the other times fire.
func TestRing_Invalid(t *testing.T) {
	t.Parallel()
	code, stdout, stderr := ringIn(t, "1s\nsoon\n2s\n", "ring", "-u")
	want := "2000-01-01T00:00:01Z @00:00:01\n2000-01-01T00:00:02Z @00:00:02\n"
	if code != exitFailure || stdout != want || stderr != `alarm ring: standard input:2: invalid time "soon": `+errTime.Error()+"\n" {
		t.Errorf("got %d, stdout %q, stderr %q, want %d and %q", code, stdout, stderr, exitFailure, want)
	}
}

// Times are read from each FILE in turn, "-" being standard input.
func TestRing_Files(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first, second, missing := filepath.Join(dir, "first"), filepath.Join(dir, "second"), filepath.Join(dir, "missing")
	writeFile(t, first, "2000-01-01T00:00:00Z\n")
	writeFile(t, second, "946684802\n")
	code, stdout, stderr := runWith(t, strings.NewReader("946684801\n"), "ring", "-u", first, missing, "-", second)
	want := "2000-01-01T00:00:00Z\n2000-01-01T00:00:01Z\n2000-01-01T00:00:02Z\n"
	if code != exitFailure || stdout != want || !strings.Contains(stderr, openError(t, missing)) {
		t.Errorf("got %d, stdout %q, stderr %q, want %d and %q", code, stdout, stderr, exitFailure, want)
	}
}

// A write to a reader that stopped, as head does, stops ring quietly. Another write error stops it, reported.
func TestRing_Write(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		err    error
		code   int
		stderr string
	}{
		{"BrokenPipe", &os.PathError{Op: "write", Path: "/dev/stdout", Err: syscall.EPIPE}, exitOK, ""},
		{"Failed", errFull, exitFailure, "alarm ring: standard output: disk full\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var stderr syncBuffer
				code := run(t.Context(), []string{"ring", "--every", "1s", "--stats"}, env{stdin: strings.NewReader(""), stdout: failing{err: tc.err}, stderr: &stderr})
				if want := tc.stderr + "alarm ring: fired 0, dropped 0\n"; code != tc.code || stderr.String() != want {
					t.Errorf("got %d, %q, want %d and %q", code, stderr.String(), tc.code, want)
				}
			})
		})
	}
}

// Cancelling ctx stops ring while it waits for standard input, which a goroutine reads.
func TestRing_Cancel(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		stdin, input := io.Pipe()
		ctx, cancel := context.WithCancel(t.Context())
		var stdout stamped
		done := make(chan int)
		go func() {
			done <- run(ctx, []string{"ring", "-u"}, env{stdin: stdin, stdout: &stdout, stderr: io.Discard})
		}()
		_, _ = io.WriteString(input, "1s\n")
		time.Sleep(2 * time.Second)
		cancel()
		code := <-done
		// The reader, still blocked on the pipe, ends.
		_ = input.Close()
		if want := "2000-01-01T00:00:01Z @00:00:01\n"; code != exitOK || stdout.String() != want {
			t.Errorf("got %d, %q, want %d and %q", code, stdout.String(), exitOK, want)
		}
	})
}

// SIGUSR1 writes the counts now.
func TestRing_Report(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		report := make(chan struct{})
		var stderr syncBuffer
		done := make(chan int)
		go func() {
			done <- run(ctx, []string{"ring", "--every", "1s"}, env{stdin: strings.NewReader(""), stdout: io.Discard, stderr: &stderr, report: report})
		}()
		time.Sleep(1500 * time.Millisecond)
		report <- struct{}{}
		synctest.Wait()
		if want := "alarm ring: fired 2, dropped 0\n"; stderr.String() != want {
			t.Errorf("got %q, want %q", stderr.String(), want)
		}
		cancel()
		if code := <-done; code != exitOK {
			t.Errorf("got %d, want %d", code, exitOK)
		}
	})
}

// SIGHUP reads --file again, and the schedule goes on from now with what it holds, or as it was if it is wrong.
func TestRing_Reload(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "set.ics")
		writeFile(t, file, "DTSTART:20000101T000000Z\nRRULE:FREQ=SECONDLY;INTERVAL=10\n")
		ctx, cancel := context.WithCancel(t.Context())
		reload := make(chan struct{})
		var (
			stdout stamped
			stderr syncBuffer
		)
		done := make(chan int)
		go func() {
			done <- run(ctx, []string{"ring", "-u", "-f", file}, env{
				stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, reload: func() <-chan struct{} { return reload },
			})
		}()
		time.Sleep(5 * time.Second)
		// Folded, and DTSTART last.
		writeFile(t, file, "RRULE:FREQ=SECONDLY;\n INTERVAL=3\nDTSTART:20000101T000000Z\n")
		reload <- struct{}{}
		time.Sleep(6500 * time.Millisecond)
		writeFile(t, file, "RRULE:FREQ=FORTNIGHTLY\n")
		reload <- struct{}{}
		time.Sleep(time.Second)
		cancel()

		code := <-done
		want := "2000-01-01T00:00:00Z @00:00:00\n2000-01-01T00:00:06Z @00:00:06\n2000-01-01T00:00:09Z @00:00:09\n2000-01-01T00:00:12Z @00:00:12\n"
		if code != exitFailure || stdout.String() != want || !strings.HasSuffix(stderr.String(), "; the schedule is kept\n") {
			t.Errorf("got %d, stdout %q, stderr %q, want %d and %q", code, stdout.String(), stderr.String(), exitFailure, want)
		}
	})
}

// -e runs the command at each time, in turn, with the time as $1 and $ALARM_TIME. A failure is reported, and the next
// time runs it again.
func TestRing_Exec(t *testing.T) {
	t.Parallel()
	passed := "2000-01-01T00:00:00Z\n2000-01-01T00:00:01Z\n"
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"Args", []string{"-e", `echo "$1 $ALARM_TIME"`}, exitOK, "2000-01-01T00:00:00Z 2000-01-01T00:00:00Z\n2000-01-01T00:00:01Z 2000-01-01T00:00:01Z\n", ""},
		{"Format", []string{"-e", `echo "$1"`, "--format", "unix"}, exitOK, "946684800\n946684801\n", ""},
		{"Count", []string{"-e", "echo fired", "-n", "1"}, exitOK, "fired\n", ""},
		{"Failed", []string{"-e", "echo fired; exit 3"}, exitFailure, "fired\nfired\n", strings.Repeat("alarm ring: 'echo fired; exit 3': exit status 3\n", 2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := runWith(t, strings.NewReader(passed), append([]string{"ring", "-u"}, tc.args...)...)
			if code != tc.code || stdout != tc.stdout || stderr != tc.stderr {
				t.Errorf("got %d, stdout %q, stderr %q, want %d, %q and %q", code, stdout, stderr, tc.code, tc.stdout, tc.stderr)
			}
		})
	}
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
