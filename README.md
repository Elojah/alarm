<p align="center">
  <img src="assets/logo.svg" alt="alarm" width="180">
</p>

# alarm

[![CI](https://github.com/Elojah/alarm/actions/workflows/ci.yml/badge.svg)](https://github.com/Elojah/alarm/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/elojah/alarm.svg)](https://pkg.go.dev/github.com/elojah/alarm)

Calls a func, or sends on a channel, at each time of a sequence, such as an [rrule](https://github.com/elojah/rrule)
set's occurrences. Nothing is allocated per time, so a rule can fire every millisecond. No dependencies; runs on TinyGo.

```sh
go get github.com/elojah/alarm
```

## Quick start

```go
set, err := rrule.ParseSet("DTSTART:20261021T000000Z\nRRULE:FREQ=SECONDLY;X-FREQ=PT0.001S") // every millisecond
if err != nil {
	return err
}

a := alarm.New(alarm.WithHolder(holder.NewSpin(time.Millisecond)))
err = a.Ring(ctx, set.Between(time.Now(), time.Time{}), func(ctx context.Context, at time.Time) {
	fmt.Println("fired", at)
})
```

| Function | Does |
| --- | --- |
| `New(...Option)` | Returns an Alarm, configured by the options. |
| `a.Ring(ctx, times, fn)` | Calls `fn` with `ctx` and each time once due, in the calling goroutine, until `times` ends, `ctx` is done or `a` is closed. |
| `a.Chan(ctx, times)` | The same, sending on the returned channel from its own goroutine. |
| `a.Reset(times)` | Makes the Ring under way drop the times it holds and read `times` instead. |
| `a.Close()` | Stops the Ring under way without waiting for it. Later ones return `ErrClosed`. |
| `a.Shutdown(ctx)` | `Close`, then waits until the Ring under way returns. |

| Option | Does |
| --- | --- |
| `WithBuffer(n)` | Makes Chan's channel hold `n` times, so that the reader may lag `n` times. |
| `WithCoalesce(d, dropped)` | Of a run of times passed by more than `d`, fires only the latest, and reports the others to `dropped`. |
| `WithHolder(h)` | Lets `h` decide when each time is due, rather than once the clock shows it. |
| `WithMiddleware(m...)` | Wraps `fn`, or Chan's send, in `m`, the first one outermost. |
| `WithPoll(d)` | Polls the clock at least every `d` while waiting, a minute by default; `d <= 0` means never. |
| `WithPuller(p)` | Lets `p` decide when each time is read ahead, rather than once the last fired. |

| Ready-made | Does |
| --- | --- |
| `holder.NewSpin(d)` | Busy-waits the last `d` before each time, rather than leaving it to the timer. |
| `middleware.MaxDelay(d, dropped)` | Drops a time passed by more than `d`, rather than firing it late, and reports it to `dropped`. |
| `middleware.Recover(recovered)` | Recovers a panic in `fn`, which would end Ring, and reports it to `recovered`. |
| `puller.NewAhead(n)` | Holds `n` times read ahead of the one waited for. |
| `puller.NewHorizon(d, n)` | Reads each time once it is due within `d`, at most `n` ahead; `n <= 0` means any number. |
| `puller.NewEvery(d, p)` | Lets `p` read only at ticks, every `d`, rather than whenever it would. |

## Time

Each time is waited for itself, not as a gap from the last: lateness from waits never adds up, and a passed time fires
at once. Start a set at now with `Between`, or drop passed times with `middleware.MaxDelay`. A wait polls the clock at
least once a minute (`WithPoll`), so a clock step or a suspend shows within it.

`fn` runs in Ring's goroutine, so the times it passes fire late, back to back, and an `fn` slower than the gap between
times makes each later one later. `middleware.MaxDelay` drops the times passed by more than its `d`, and `WithCoalesce`
fires only the latest of them. Both report what they drop.

## Stopping and changing the sequence

An Alarm rings one sequence at a time. `Reset`, `Close` and `Shutdown` reach the Ring under way from any goroutine,
`fn` included, once the `fn` call in progress returns:

- `Reset` drops the times held and reads the new sequence, such as a rule edited while it rings. `fn` can Reset to the
  next time it computes.
- `Close` stops the Ring without waiting, so `fn` can call it. `Shutdown` also waits until it returns, or its `ctx` is
  done.

Neither cancels `fn`'s `ctx`: cancel Ring's to interrupt `fn`.

## Reading ahead

A time is read once the last fired, so a slow sequence, such as one read from a store, delays the next. `WithPuller`
reads ahead while Ring waits: `puller.NewHorizon(time.Minute, 1000)` reads each time a minute before it, at most 1000
held. `puller.NewEvery(15*time.Minute, puller.NewHorizon(24*time.Hour, 0))` reads a day ahead in a burst every 15
minutes rather than one time at a time. A read still blocks Ring, so the puller asks for none while a time is due or a
spin runs. `WithCoalesce` reads one before a time passed by more than its `d`.

## Precision

On Linux a timer fires up to a millisecond late. `holder.NewSpin` busy-waits the end of each wait instead, taking a
core while it does.

Intel Core Ultra 5 226V, GOMAXPROCS 8 (`make bench`):

| Every | Spin | p50 late | p99 late | CPU |
| --- | --- | --- | --- | --- |
| 1ms | | 363µs | 1085µs | 10% |
| 1ms | 1ms | <1µs | <1µs | 100% |
| 10ms | | 668µs | 1276µs | 3% |
| 10ms | 1ms | 1µs | 2µs | 9% |

Without a spin, Ring costs what a `time.Ticker` does, without its drift. A passed time costs Ring 75ns, 350ns with a
Reset from `fn` at each, and Chan 650ns for the handoff to the reader, 240ns with `WithBuffer(64)`.

## Command line

The `alarm` command puts the library in a shell pipeline. `alarm ring` waits for each time of a schedule, then writes
it to standard output, or runs a command with `-e`. `alarm list` writes a schedule's times without waiting, to check a
rule. A schedule is `--every D`, at whole multiples of `D`. It can also be an RFC 5545 set, given line by line with
`-r` or in a file with `-f`. Without either, `ring` reads times from its files or standard input, one per line: RFC
3339, Unix seconds, or a duration from the start.

```sh
make install

# Each whole minute, as cron, and every 10ms to the microsecond, to a consumer.
alarm ring --every 1m -e 'curl -fsS https://example.test/ping'
alarm ring -r 'FREQ=SECONDLY;X-FREQ=PT0.01S' --spin 1ms | consumer
# At 5s and 10s from now, then on Christmas Eve.
printf '5s\n10s\n2026-12-24T18:00:00+01:00\n' | alarm ring
# The next three Mondays at 09:00, and a backup that skips the times it overran: kill -HUP re-reads backup.ics.
alarm list -r 'DTSTART:20260105T090000Z' -r 'RRULE:FREQ=WEEKLY;BYDAY=MO' -n 3
alarm ring -f backup.ics --coalesce 1s -e backup.sh
```

A command runs with the time as `$1` and `$ALARM_TIME`, in turn with the times, so `--max-delay` and `--coalesce`
drop those an overrun passed. `--spin`, `--max-delay`, `--coalesce` and `--poll` are the options of the same names.
`alarm COMMAND --help` lists a command's flags.

The command exits with 1 once something failed, or 2 for a mistake on the command line. SIGUSR1 writes how many
times fired and were dropped. SIGHUP reads `-f` again and Resets the alarm with it. SIGINT or SIGTERM, or SIGHUP
without `-f`, stops it once the command it runs returns, and the process then dies of it. `cmd/alarm` is a module of
its own, to keep pflag and rrule out of the library's go.mod. It builds against the working tree, so install it from
a clone.

## Examples

Run one with `go run ./examples/01-ring`.

| Example | Shows |
| --- | --- |
| [`01-ring`](examples/01-ring/main.go) | Pulses from an iterator, with `Ring` and `holder.NewSpin`. |
| [`02-chan`](examples/02-chan/main.go) | Times from a slice, received from `Chan`. |
| [`03-max-delay`](examples/03-max-delay/main.go) | A passed time dropped, and reported, by `middleware.MaxDelay`. |
| [`04-horizon`](examples/04-horizon/main.go) | Times read ahead by `puller.NewHorizon`. |
| [`05-reset`](examples/05-reset/main.go) | An endless sequence replaced from `fn` by `Reset`. |
| [`06-shutdown`](examples/06-shutdown/main.go) | Times received from `Chan` until the reader calls `Shutdown`. |
| [`07-gateway`](examples/07-gateway/main.go) | A probe polled over [Modbus](https://github.com/elojah/modbus) every 10ms by an rrule set, each reading fanned out by [multicast](https://github.com/elojah/multicast) to a local store and to the cloud over [MQTT](https://github.com/elojah/mqtt). |
| [`08-adaptive`](examples/08-adaptive/main.go) | A pump sampled over Modbus every 100ms while idle and every 10ms while running, switching rules with `Reset`, its starts and stops sent over MQTT. |
| [`09-coalesce`](examples/09-coalesce/main.go) | A call longer than the gap, after which `WithCoalesce` fires only the latest of the times it passed. |

`07-gateway` and `08-adaptive` are modules of their own, to keep rrule, multicast, modbus and mqtt out of the library's
go.mod: `go run -C examples/07-gateway .`. `fake.go` simulates their device, a `modbus.Handler` behind a
`modbus.Loopback`, and the cloud, an `mqtt.Broker` over `net.Pipe`, in process, and fakes their local store.

## Development

```sh
make check    # lint, and tests with -race
make bench    # cost of a time, and lateness on the real clock
make tinygo   # with TinyGo: the tests, and the examples run and built for a Pico
make install  # the alarm command
```

## License

MIT.
