# Design: Delivery retries and idempotency keys

> Issue: https://github.com/serpro69/agentstakk-demo/issues/1
> Implementation: [./implementation.md](./implementation.md)
> Tasks: [./tasks.md](./tasks.md)

## Problem

When a subscriber returns a 5xx or times out (for example during its own deploy), the relay logs the failure and drops the event. Producers also retry their own requests when they don't get a timely response, so subscribers can receive the same event more than once.

Framing: how might we make event delivery survive subscriber outages and duplicate producer requests, for services that consume relay events, without persisting anything across restarts?

## Foundations (confirmed)

- **Primary user:** subscriber service owners — teams running endpoints that receive relay events and need them to survive their own deploys without double-processing.
- **Success:** a subscriber that returns 5xx or times out for less than the total backoff window still receives each accepted event. A producer that resubmits an event with a key the relay already accepted gets the original event's id and triggers no new delivery by the relay. Delivery to a subscriber is at-least-once (see "Delivery guarantees"), and subscribers can deduplicate using the identifiers the relay sends.
- **Constraints:**
  - In-memory only; nothing persists across restarts.
  - Standard library only, no new dependencies (`go 1.24`; the code uses `net/http` and `log/slog`).
  - `POST /events` keeps its `202 {"id": "..."}` contract.
  - Configuration comes from env vars read in `main.go`, like the existing ones.
- **Size and lifetime:** a small demo relay, a handful of subscribers, a long-lived process. Proportionality should be judged against that.

## Requirements (from the issue)

1. **Retries.** Retry failed deliveries with exponential backoff. The maximum number of attempts and the base delay are configurable through env vars with sensible defaults.
2. **Idempotency keys.** `POST /events` accepts an optional `Idempotency-Key` header. A key the relay has already accepted is not delivered again, and the relay returns the original event's id.
3. **Key forwarding.** The relay passes the key to subscribers in an `Idempotency-Key` header.

Out of scope (issue): persisting events or keys across restarts.

## Design

### Delivery model

A worker takes an event off the queue and starts one goroutine per subscriber, then moves on. Each goroutine owns the retry loop for one (event, subscriber) pair, so a failing subscriber delays only itself.

**Bounding.** Starting a delivery goroutine first acquires a slot from a semaphore of size `MaxInFlight`. When no slot is free the worker blocks, the queue fills, and `POST /events` returns 503 as it does today. This is a separate bound from `Workers`: sizing it to `Workers` would let a few deliveries to one down subscriber hold every slot and stall healthy subscribers, which is the head-of-line blocking this design avoids. A worker waiting for a slot gives up if the relay is shutting down.

Consequences to document:
- `RELAY_WORKERS` is the number of dispatchers, not the number of concurrent deliveries. `RELAY_MAX_IN_FLIGHT` bounds concurrent deliveries.
- There is no ordering guarantee between events, and retries make reordering likelier.
- `RELAY_MAX_ATTEMPTS=1` disables retries but does not restore the old strictly bounded-by-workers behavior.

Each attempt:
- builds a fresh request with a fresh body reader, because `Client.Do` may close the body asynchronously and a consumed body cannot be replayed;
- sets `Content-Type`, and `Idempotency-Key` when the event has a key;
- drains and closes the response body so HTTP/1.x connections can be reused;
- counts a 2xx response as success.

The relay does not follow redirects: it uses a copy of the configured client with redirect-following disabled, so a 3xx response is returned and counts as a permanent failure. Otherwise a 302 would turn the POST into a bodyless GET and a 200 from that could be logged as a successful delivery.

Retryable outcomes: a transport error, a timeout, a 5xx, or a 429. Any other status (including 3xx and other 4xx) is a permanent failure that is logged and not retried. The delay before the next attempt is `base × 2^(attempt-1)`, with no jitter, since the issue does not ask for it. The sleep races a timer against the relay's cancellation signal. The final failure is logged with the attempt count.

### Delivery guarantees

Delivery is at-least-once, and a few distinct outcomes follow:
- **Duplicate producer submission:** a key the relay already accepted enqueues nothing and returns the original id. The relay does not deliver again.
- **Duplicate at a subscriber:** if a subscriber processes an event but the 2xx is lost to a timeout, the retry delivers it again. Go's transport may also replay a request carrying an `Idempotency-Key` header on a reused-connection failure inside a single `Do` call, so a subscriber can see more requests than `MaxAttempts` counts relay attempts.
- **No delivery:** if every attempt fails, the event is dropped. The stored key then stops a later producer retry from reviving it. That is the accepted cost of the in-memory, no-eviction design.

What subscribers should deduplicate on:
- The event `id` in the body. It is stable across every attempt of one event, and every event has one. This is the key for relay retries.
- The forwarded `Idempotency-Key`, when present. It identifies the producer's logical event, so it also catches a producer resubmission after a relay restart, when the in-memory store is lost and the event gets a new `id`.

### Shutdown

`Start` derives a cancellable context for the relay from the context passed in, and the attempt loop and semaphore wait read cancellation from it. `Close` marks the relay closed, closes the queue, waits for the workers, then waits for in-flight deliveries. If `Config.DrainTimeout` is set and expires, `Close` cancels the relay context so sleeping retries abort and are logged as abandoned. A zero `DrainTimeout` waits without limit. `main.go` sets it to 10 seconds, matching its HTTP shutdown timeout.

**Submit safety.** `Submit` takes the relay mutex and checks the closed flag, which `Close` sets under the same mutex before closing the queue. A submit after `Close` returns `ErrClosed` instead of panicking on a send to a closed channel. This matters because `run` can return when HTTP `Shutdown` times out, running the deferred `Close` while a handler is still active. The server maps `ErrClosed` to 503, like a full queue.

### Idempotency

The key store lives in `relay`, keeping `server` a thin HTTP layer. `Submit` changes from `Submit(Event) error` to `Submit(Event) (id string, err error)`, with the key carried on `Event.IdempotencyKey`. The relay owns the check-and-reserve decision.

With a non-empty key, under the relay mutex (after the closed check):
1. If the key is already stored, return the stored id. Nothing is enqueued.
2. Otherwise reserve the key with the new event's id and attempt the non-blocking enqueue.
3. If the enqueue fails with `ErrQueueFull`, delete the reservation, so the producer's retry is treated as new.

The enqueue is non-blocking, so the lock is held only briefly, and concurrent requests with the same key cannot both pass. Without a key, `Submit` still takes the lock for the closed check and otherwise behaves as today. The server reads the `Idempotency-Key` header, treats a whitespace-only value as absent, rejects a key longer than 255 bytes with 400, and writes the id `Submit` returns. A duplicate returns the same `202 {"id": ...}` as a first submit.

The length cap exists because the store is never evicted: the server already caps the body, and without a cap a single key could hold up to the header limit (about 1 MB by default) for the life of the process.

`Event.IdempotencyKey` is tagged `json:"-"`, so it is forwarded as a header and never appears in the delivered JSON body.

### Configuration

| Variable | Default | Meaning |
|---|---|---|
| `RELAY_MAX_ATTEMPTS` | `6` | Total attempts per subscriber, including the first. `1` disables retries. |
| `RELAY_RETRY_BASE_DELAY_MS` | `1000` | Delay before the second attempt; doubles each time. |
| `RELAY_MAX_IN_FLIGHT` | `4096` | Upper bound on concurrent (event, subscriber) deliveries, including ones sleeping between retries. |

With the defaults, the delays are 1, 2, 4, 8 and 16 seconds, about 31 s in total. This covers a typical single-instance restart with health checks, which a 7.5 s window would not. Shutdown abandons pending retries after the 10 s drain timeout, so a restart of the relay itself loses events still retrying.

`relay.Config` gains `MaxAttempts`, `BaseDelay`, `MaxInFlight` and `DrainTimeout`. Zero values give a single attempt, no drain limit and a default in-flight bound, so existing tests keep their current behavior.

## Assumptions

1. A subscriber outage lasts less than the total backoff window (about 31 s at defaults). A longer outage still loses the event, and that is accepted.
2. Sizing for this demo: peak load of at most about 50 events per second, and at most about 100,000 keyed events over the process lifetime. With keys capped at 255 bytes, the key store stays under roughly 40 MB in the worst case. If the real numbers are far higher, add eviction and revisit `MaxInFlight`.
3. The default `MaxInFlight` of 4096 covers those loads: at 50 events per second, a subscriber that is down and answering quickly for the full ~31 s window holds about 1,550 deliveries, so two such subscribers fit. A subscriber whose every attempt hits the 10 s client timeout holds each delivery for about 91 s (about 4,550 at peak), which exceeds the bound. Beyond the bound, workers block, healthy subscribers wait, and producers see 503 rather than the relay growing without bound. Worst-case memory at the bound is a few tens of MB (goroutine stacks; each event's body is shared across its subscribers). (Revised 2026-11-28: the original default of 256 filled in about 5 s at peak; raised by user decision during Task 1.)
4. A subscriber that already received an event can safely receive a duplicate when the 2xx response is lost to a timeout. Subscribers deduplicate on the body `id` or the forwarded key.
5. "Retryable" means a transport error, a timeout, a 5xx (500–599), or a 429. Everything else, including redirects, is a permanent failure. Accepted exception (user decision, 2026-11-28): a 3xx whose `Location` header does not parse reaches the relay as a `Client.Do` error, because Go parses `Location` before calling `CheckRedirect`, so it is retried like a transport error.
6. Events without an `Idempotency-Key` are never deduplicated by the relay.

## Not Doing

- Persisting events or keys across restarts — out of scope in the issue.
- Key TTL or eviction — the scale is small; the unbounded growth is documented and bounded per entry by the key length cap, not solved.
- A dead-letter queue or retry state exposed over the API — nothing requests it.
- A timer-based re-enqueue scheduler — overbuilt for this scale.
- Per-subscriber retry configuration — one global setting covers all subscribers.
- Ordering guarantees between events — retries make strict ordering impractical and the issue does not ask for it.
- `Retry-After` handling and a maximum backoff delay — the issue does not ask for them.
- Matching a reused key against the request body — the issue doesn't ask for it, so a reused key with a different body returns the original id.

## Rejected Alternatives

- **Inline retry in the worker (A):** a down subscriber pins every worker for the backoff window, stalling healthy subscribers and eventually filling the queue. That is the failure this issue targets.
- **Timer-based re-enqueue (C):** it keeps workers free and concurrency bounded, but adds timer, re-enqueue and shutdown-cancellation complexity that isn't justified at this scale.
- **Semaphore sized to `Workers`:** it bounds concurrency but a few deliveries to one down subscriber then hold every slot, bringing back head-of-line blocking.

## Verified technical facts

Checked against the Go standard library source (the local toolchain is 1.26.4, not 1.24):
- `Client.Do` returns a nil response and a `*url.Error` on `Client.Timeout`, and `Timeout()` is true (check with `errors.As` to `net.Error`). A non-2xx status is not an error.
- The body must be read to EOF and closed for HTTP/1.x connection reuse.
- A `Request` should not be reused for a retry: `Do` may close the body asynchronously. Build a new request per attempt.
- Unreferenced timers are garbage-collectable from Go 1.23, only when `go.mod` declares 1.23 or later. This repo declares 1.24.
- `sync.WaitGroup.Go` arrived in Go 1.25. Use `wg.Add(1)` plus `go`.
- By default the client follows 301, 302 and 303 redirects with a bodyless GET for a POST, and `CheckRedirect` returning `http.ErrUseLastResponse` returns the 3xx response instead.
- The transport treats a request with an `Idempotency-Key` or `X-Idempotency-Key` header as replayable, so it can resend a keyed POST on certain reused-connection failures within one `Do` call.
- A send on a closed channel panics even inside a `select` with a `default`.
