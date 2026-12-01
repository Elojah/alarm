package main

import (
	"strings"
	"testing"
	"testing/synctest"
)

func TestList(t *testing.T) {
	t.Parallel()
	weekly := []string{"-r", "DTSTART:20260105T090000Z", "-r", "RRULE:FREQ=WEEKLY;BYDAY=MO", "-r", "EXDATE:20260112T090000Z"}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"Every", []string{"--every", "1h", "--from", "2026-01-01T00:30:00Z", "-n", "3"}, "2026-01-01T01:00:00Z\n2026-01-01T02:00:00Z\n2026-01-01T03:00:00Z\n"},
		{"Every_From", []string{"--every", "1h", "--from", "2026-01-01T01:00:00Z", "-n", "1"}, "2026-01-01T01:00:00Z\n"},
		{"Every_Until", []string{"--every", "1h", "--from", "2026-01-01T00:00:00Z", "--until", "2h", "-n", "0"}, "2026-01-01T00:00:00Z\n2026-01-01T01:00:00Z\n"},
		{"Rule", append([]string{"--from", "2026-01-01T00:00:00Z", "-n", "3"}, weekly...),
			"2026-01-05T09:00:00Z\n2026-01-19T09:00:00Z\n2026-01-26T09:00:00Z\n"},
		{"Rule_From", append([]string{"--from", "2026-01-20T00:00:00Z", "-n", "2", "--format", "unix"}, weekly...), "1769418000\n1770022800\n"},
		{"Rule_Until", append([]string{"--from", "2026-01-01T00:00:00Z", "--until", "2026-01-26T09:00:00Z", "-n", "0"}, weekly...),
			"2026-01-05T09:00:00Z\n2026-01-19T09:00:00Z\n"},
		{"Rule_Count", []string{"-r", "DTSTART:20260105T090000Z", "-r", "FREQ=DAILY;COUNT=2", "--from", "2026-01-01T00:00:00Z", "-n", "0"},
			"2026-01-05T09:00:00Z\n2026-01-06T09:00:00Z\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := runWith(t, strings.NewReader(""), append([]string{"list", "-u"}, tc.args...)...)
			if code != exitOK || stdout != tc.want || stderr != "" {
				t.Errorf("got %d, stdout %q, stderr %q, want %d and %q", code, stdout, stderr, exitOK, tc.want)
			}
		})
	}
}

// A set without DTSTART starts at --from, or now.
func TestList_Start(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		code, stdout, stderr := runWith(t, strings.NewReader(""), "list", "-u", "-r", "FREQ=DAILY", "-n", "2")
		if want := "2000-01-01T00:00:00Z\n2000-01-02T00:00:00Z\n"; code != exitOK || stdout != want || stderr != "" {
			t.Errorf("got %d, stdout %q, stderr %q, want %d and %q", code, stdout, stderr, exitOK, want)
		}
	})
}

// A --file that does not open, or does not parse, is a failure, not a mistake on the command line.
func TestList_File(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	valid, invalid := dir+"/valid.ics", dir+"/invalid.ics"
	writeFile(t, valid, "DTSTART:20260105T090000Z\r\nRRULE:FREQ=DAILY\r\n\r\n")
	writeFile(t, invalid, "RRULE:FREQ=DAILY;BYDAY=XX\n")
	for _, tc := range []struct {
		name   string
		file   string
		code   int
		stdout string
		stderr string
	}{
		{"Valid", valid, exitOK, "2026-01-05T09:00:00Z\n2026-01-06T09:00:00Z\n", ""},
		{"Invalid", invalid, exitFailure, "", "alarm list: " + invalid + ": rrule:"},
		{"Missing", dir + "/missing.ics", exitFailure, "", "alarm list: open " + dir + "/missing.ics: no such file or directory\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := runWith(t, strings.NewReader(""), "list", "-u", "-f", tc.file, "--from", "2026-01-01T00:00:00Z", "-n", "2")
			if code != tc.code || stdout != tc.stdout || !strings.HasPrefix(stderr, tc.stderr) {
				t.Errorf("got %d, stdout %q, stderr %q, want %d, %q and %q", code, stdout, stderr, tc.code, tc.stdout, tc.stderr)
			}
		})
	}
}
