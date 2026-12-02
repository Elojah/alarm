package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
)

// syncBuffer is a bytes.Buffer safe for concurrent use: a command, its watcher and the commands it runs write at once.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.b.String()
}

// runWith runs args with stdin, and returns the exit status, stdout and stderr.
func runWith(t *testing.T, stdin io.Reader, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr syncBuffer
	code := run(t.Context(), args, env{stdin: stdin, stdout: &stdout, stderr: &stderr})

	return code, stdout.String(), stderr.String()
}

// openError is the error opening path gives, which Go and TinyGo word differently for a missing file.
func openError(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // A path the test made.
	if err == nil {
		_ = f.Close()
		t.Fatalf("%s opens", path)
	}

	return err.Error()
}

func TestRun_Help(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"--help"}, {"-h"}, {"help"}, {"help", "ring"}, {"ring", "--help"}, {"list", "-h"}, {"ring", "--help", "--every", "0"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := runWith(t, strings.NewReader(""), args...)
			if code != exitOK || !strings.HasPrefix(stdout, "Usage: alarm ") || stderr != "" {
				t.Errorf("got %d, stdout %q, stderr %q, want %d and the help on stdout", code, stdout, stderr, exitOK)
			}
		})
	}
}

func TestRun_Version(t *testing.T) {
	t.Parallel()
	code, stdout, _ := runWith(t, strings.NewReader(""), "--version")
	if code != exitOK || !strings.HasPrefix(stdout, "alarm ") {
		t.Errorf("got %d, %q, want %d and the version", code, stdout, exitOK)
	}
}

func TestRun_Usage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "alarm: missing command\n"},
		{[]string{"bogus"}, `alarm: unknown command "bogus"` + "\n"},
		{[]string{"help", "bogus"}, `alarm: unknown command "bogus"` + "\n"},
		{[]string{"ring", "--bogus"}, "alarm ring: unknown flag: --bogus\n"},
		{[]string{"ring", "--every", "0"}, "alarm ring: invalid period 0s: want more than 0\n"},
		{[]string{"ring", "--every", "1s", "-r", "FREQ=DAILY"}, "alarm ring: --every, --rule and --file exclude each other\n"},
		{[]string{"ring", "-f", ""}, "alarm ring: empty file name\n"},
		{[]string{"ring", "-r", "FREQ=BOGUS"}, "alarm ring: rrule: syntax error"},
		{[]string{"ring", "-r", "DTSTART:2026"}, "alarm ring: rrule:"},
		{[]string{"ring", "--every", "1s", "extra"}, `alarm ring: unexpected operand "extra"`},
		{[]string{"ring", "--format", "iso"}, `alarm ring: invalid format "iso": want rfc3339 or unix` + "\n"},
		{[]string{"ring", "-n", "-1"}, "alarm ring: invalid count -1: want 0, no limit, or more\n"},
		{[]string{"ring", "--until", "soon"}, `alarm ring: invalid --until "soon": want RFC 3339`},
		{[]string{"ring", "--spin", "-1ms"}, "alarm ring: invalid --spin -1ms: want 0 or more\n"},
		{[]string{"ring", "--max-delay", "-1s"}, "alarm ring: invalid --max-delay -1s: want 0 or more\n"},
		{[]string{"ring", "--coalesce", "-1s"}, "alarm ring: invalid --coalesce -1s: want 0 or more\n"},
		{[]string{"ring", "--poll", "-1s"}, "alarm ring: invalid --poll -1s: want 0 or more\n"},
		{[]string{"list"}, "alarm list: missing schedule: --every, --rule or --file\n"},
		{[]string{"list", "--every", "1h", "extra"}, `alarm list: unexpected operand "extra"` + "\n"},
		{[]string{"list", "--every", "1h", "--from", "later"}, `alarm list: invalid --from "later": want RFC 3339`},
		{[]string{"list", "--every", "1h", "-n", "-1"}, "alarm list: invalid count -1: want 0, all, or more\n"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := runWith(t, strings.NewReader(""), tc.args...)
			if code != exitUsage || stdout != "" || !strings.HasPrefix(stderr, tc.want) || !strings.Contains(stderr, "--help' for more") {
				t.Errorf("got %d, stdout %q, stderr %q, want %d and %q", code, stdout, stderr, exitUsage, tc.want)
			}
		})
	}
}
