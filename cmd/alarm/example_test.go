package main

import (
	"context"
	"os"
	"strings"
)

// example runs args with input as stdin, and stdout and stderr as the example's output.
func example(input string, args ...string) {
	run(context.Background(), args, env{stdin: strings.NewReader(input), stdout: os.Stdout, stderr: os.Stdout})
}

// Times passed fire at once, in order, here written as Unix seconds. Times to come would each wait for its own.
func Example_ring() {
	example("2026-01-05T09:00:00Z\n2026-01-05T09:00:00.25Z\n", "ring", "--format", "unix")

	// Output:
	// 1767603600
	// 1767603600.25
}

// A backup at each time, but none for the times passed by more than a second, such as while the machine slept.
func Example_maxDelay() {
	example("-1h\n-1m\n10ms\n", "ring", "--max-delay", "1s", "--stats", "-e", "echo backup")

	// Output:
	// backup
	// alarm ring: fired 1, dropped 2
}

// Of a run of times passed, only the latest fires: a report that missed three hours runs once.
func Example_coalesce() {
	example("2026-01-05T09:00:00Z\n2026-01-05T10:00:00Z\n2026-01-05T11:00:00Z\n", "ring", "-u", "--coalesce", "1m", "--stats")

	// Output:
	// 2026-01-05T11:00:00Z
	// alarm ring: fired 1, dropped 2
}

// Mondays at 09:00 UTC but the 12th, from the 1st of January: what ring would fire.
func Example_list() {
	example("", "list", "-u", "--from", "2026-01-01T00:00:00Z", "-n", "3",
		"-r", "DTSTART:20260105T090000Z", "-r", "RRULE:FREQ=WEEKLY;BYDAY=MO", "-r", "EXDATE:20260112T090000Z")

	// Output:
	// 2026-01-05T09:00:00Z
	// 2026-01-19T09:00:00Z
	// 2026-01-26T09:00:00Z
}
