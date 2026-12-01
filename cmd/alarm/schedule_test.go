package main

import (
	"testing"
	"time"
)

func TestParseTime(t *testing.T) {
	t.Parallel()
	start := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		in   string
		want time.Time
	}{
		{"90s", start.Add(90 * time.Second)},
		{"-1.5h", start.Add(-90 * time.Minute)},
		{"0", start},
		{"946684800", start},
		{"946684800.25", start.Add(250 * time.Millisecond)},
		{"946684800.000000001", start.Add(1)},
		{"-0.5", time.Unix(0, 0).Add(-500 * time.Millisecond)},
		{"-1.5", time.Unix(0, 0).Add(-1500 * time.Millisecond)},
		{"2026-01-05T09:00:00+01:00", time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)},
		{"2026-01-05T09:00:00.123456789Z", time.Date(2026, 1, 5, 9, 0, 0, 123456789, time.UTC)},
	} {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()
			got, err := parseTime(tc.in, start)
			if err != nil || !got.Equal(tc.want) {
				t.Errorf("got %v, %v, want %v", got, err, tc.want)
			}
		})
	}
	for _, in := range []string{"", "bogus", "1.", ".5", "-", "--1", "1.1234567890", "1e9", "2026-01-05", "9223372036854775808"} {
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			if got, err := parseTime(in, start); err == nil {
				t.Errorf("got %v, want an error", got)
			}
		})
	}
}

func TestFormatter(t *testing.T) {
	t.Parallel()
	paris := time.FixedZone("CET", 3600)
	at := time.Date(2026, 1, 5, 9, 0, 0, 0, paris)
	for _, tc := range []struct {
		name string
		f    formatter
		at   time.Time
		want string
	}{
		{"RFC3339", formatter{format: "rfc3339"}, at, "2026-01-05T09:00:00+01:00\n"},
		{"RFC3339_UTC", formatter{format: "rfc3339", utc: true}, at, "2026-01-05T08:00:00Z\n"},
		{"RFC3339_Fraction", formatter{format: "rfc3339", utc: true}, at.Add(250 * time.Millisecond), "2026-01-05T08:00:00.25Z\n"},
		{"Unix", formatter{format: "unix"}, at, "1767600000\n"},
		{"Unix_Fraction", formatter{format: "unix"}, at.Add(250 * time.Millisecond), "1767600000.25\n"},
		{"Unix_Nanosecond", formatter{format: "unix"}, at.Add(1), "1767600000.000000001\n"},
		{"Unix_Negative", formatter{format: "unix"}, time.Unix(-1, 0), "-1\n"},
		{"Unix_NegativeFraction", formatter{format: "unix"}, time.Unix(0, 0).Add(-500 * time.Millisecond), "-0.5\n"},
		{"Unix_NegativeWhole", formatter{format: "unix"}, time.Unix(0, 0).Add(-1500 * time.Millisecond), "-1.5\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := string(tc.f.append(nil, tc.at))
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			// What ring writes, ring reads back.
			if back, err := parseTime(got[:len(got)-1], time.Time{}); err != nil || !back.Equal(tc.at) {
				t.Errorf("read back %v, %v, want %v", back, err, tc.at)
			}
		})
	}
}

// Writing a time into a buffer it fits allocates nothing, so that ring writes none per time.
//
//nolint:paralleltest // AllocsPerRun panics in a parallel test.
func TestFormatter_Allocs(t *testing.T) {
	at := time.Date(2026, 1, 5, 9, 0, 0, 123456789, time.FixedZone("CET", 3600))
	for _, format := range []string{"rfc3339", "unix"} {
		t.Run(format, func(t *testing.T) {
			f := formatter{format: format}
			buf := make([]byte, 0, 64)
			if allocs := testing.AllocsPerRun(100, func() { buf = f.append(buf[:0], at) }); allocs != 0 {
				t.Errorf("got %v allocs, want 0", allocs)
			}
		})
	}
}
