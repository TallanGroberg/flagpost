# Flagpost

A small A/B experiment assignment and readout service in Go. Deterministic
hashed assignment, deduplicated event logging, and a statistical readout
with a two-proportion z-test. Standard library only, no dependencies.

I built Flagpost to learn Go and growth experimentation hands-on: how
assignment, exposure logging, and significance testing actually fit
together, and where each one can quietly go wrong.

## Quickstart

```sh
go run ./cmd/flagpost            # listens on :8080, 50/50 split
# or
docker compose up --build
```

Assign a user to a variant:

```sh
curl 'localhost:8080/assign?experiment=onboarding&user=123'
# {"experiment":"onboarding","user":"123","variant":"A","bucket":6238}
```

Log an exposure, then a conversion. The server derives the variant; the
client never sends it.

```sh
curl -X POST localhost:8080/events \
  -d '{"experiment":"onboarding","user":"123","type":"exposure"}'
# 201 {"experiment":"onboarding","user":"123","type":"exposure","variant":"A","recorded":true}

curl -X POST localhost:8080/events \
  -d '{"experiment":"onboarding","user":"123","type":"conversion"}'
# 201 {"experiment":"onboarding","user":"123","type":"conversion","recorded":true}
```

Read the results:

```sh
curl 'localhost:8080/results?experiment=onboarding'
```

Retries are safe. Posting the same exposure again returns 200 with
`"recorded":false` and changes nothing, so a client that times out can
resend without double-counting.

## How assignment works

Assignment is a pure function, not stored state. The server hashes
`experiment:user` with SHA-256, takes the first 8 bytes as a number, and
maps it into a bucket space of 0 to 9999. Users whose bucket falls below
the allocation (in basis points, 5000 is 50/50) get variant B; everyone
else gets A.

Three properties fall out of that design:

- **Stable.** The same user gets the same variant on every device, every
  instance, and after every restart, because there is no state to lose or
  disagree about. Keying on the user rather than the session also avoids
  contaminating the experiment with people who saw both variants.
- **Independent across experiments.** Hashing the experiment name with the
  user ID re-randomizes each experiment, so the same cohort is not always
  first in line for a treatment.
- **Rampable.** A 0 to 9999 bucket space supports uneven splits, added
  variants, and staged rollouts. Widening B never flips an existing B user
  out, and shrinking allocation to 0 is a clean kill switch.

SHA-256 over a faster hash like FNV-1a is deliberate. On a server
endpoint its cost is irrelevant next to network latency, and its
avalanche matters because keys share the experiment prefix and differ
only in the user suffix, the input shape where weaker hashes can cluster
buckets and silently bias the split. A hot client-side loop at very high
call volume would justify revisiting this with MurmurHash or xxhash.

Allocation is operator configuration, a startup flag, never a request
parameter. Starting, stopping, or ramping an experiment is a deliberate
act by whoever runs the service, and every caller sees the same split.

## How events are counted

- Exposures dedupe to one per user per experiment. Counting repeat
  exposures would inflate the denominator with correlated observations,
  shrink the p-value artificially, and over-weight heavy users.
- A conversion counts only for a user with a prior exposure, and it is
  credited to the variant stored at first exposure, the treatment the
  user actually saw. The variant is never re-derived at conversion time,
  because allocation may have ramped since exposure.
- A conversion with no prior exposure is an orphan. It is counted in
  neither numerator nor denominator, even if the exposure arrives later,
  and it is reported separately in `orphan_conversions`. Backfilling an
  exposure for it would corrupt the denominator and hide instrumentation
  bugs; a spike in orphans is itself the signal that logging is broken.

## How results are computed

`/results` returns per-variant exposures, conversions, and rates, the
absolute difference, relative lift, a z-score, a two-tailed p-value, and
a significance call at alpha 0.05.

The test is a two-proportion z-test with a pooled standard error: the
p-value is computed in the world where both variants draw from one
underlying proportion, so the estimate of that proportion uses all the
data. A p-value of 0.04 means a gap at least this large would appear by
chance about 4% of the time if the variants were truly identical. It does
not mean there is a 96% chance B is better.

Percentages alone mislead, which is why counts are always returned
alongside rates. 9.4% versus 12.1% at 1,000 users per variant is
z = 1.95, p = 0.051, not significant. The identical percentages at
10,000 per variant are z = 6.16, conclusive. That pair is a regression
test in `internal/stats`.

Below 30 exposures per variant, counts and rates are reported but the
significance call is withheld with an explanatory note. The z-test rests
on a normal approximation that does not hold at 1 conversion versus 3,
and returning a confident-looking number known to be unfounded is worse
than returning none.

## Design tradeoffs and honest limits

- **Peeking.** This is a fixed-horizon test. Checking results repeatedly
  and stopping at the first p below 0.05 inflates the false-positive rate
  well above 5%, because the p-value wanders as data arrives and will dip
  below the threshold by chance if watched long enough. Decide the sample
  size in advance and read once, or use a sequential method. This is the
  limit that can silently ship the wrong variant; the rest are merely
  operational.
- **In-memory store.** Counts reset on restart. The store sits behind a
  small `Store` interface defined by what the handlers need, so a
  persistent implementation slots in without handler changes. That is
  the first thing I would build next: with events in Postgres, progress
  is a few SQL queries, results survive deploys, and exposure records
  become auditable per user.
- **One global allocation.** Every experiment shares the startup
  allocation. Per-experiment configuration, with an experiment registry,
  comes after persistence. A registry would also let `/results` return an
  honest 404 for unknown experiments; today unknown and empty are
  indistinguishable, so both return 200 with zero counts.
- **Orphan conversions are dropped.** Genuinely out-of-order events lose
  a few true conversions. That is acceptable while the loss hits both
  variants evenly; uneven orphan counts by variant would themselves be a
  bug signal.
- **No auth, no admin UI.** Out of scope for a learning project. Do not
  expose this to the internet as is.

## Running and testing

```sh
go run ./cmd/flagpost -addr :8080 -allocation 5000
go test -race ./...
go vet ./...
```

The server shuts down gracefully on SIGINT and SIGTERM: it stops
accepting new connections and drains in-flight requests under a 10 second
deadline, falling back to a hard close only if the drain times out.
Exiting immediately would sever events clients believe were recorded.

The Dockerfile is a multi-stage build. The final image is the static
binary on `scratch`, running as nobody: no shell, no source, no toolchain
for an attacker to use, at the cost of not being able to exec into the
container to debug.

## Layout

- `cmd/flagpost` - flags, wiring, graceful shutdown
- `internal/assign` - deterministic hashed assignment, pure functions
- `internal/store` - deduplicated event counts behind a `Store` interface
- `internal/stats` - rates, lift, two-proportion z-test, small-sample guard
- `internal/httpapi` - thin handlers: validate, call the packages, render JSON

Pure logic is separated from I/O throughout, and every package is tested,
including concurrency tests under the race detector and handler tests
through `httptest` with no socket and no database.
