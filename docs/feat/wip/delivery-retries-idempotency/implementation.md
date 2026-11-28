# Implementation: Delivery retries and idempotency keys

> Design: [./design.md](./design.md)
> Tasks: [./tasks.md](./tasks.md)

## Codebase orientation

The relay is a small Go service (`go 1.24`, standard library only):

- `main.go` — reads env vars (`envInt`, `envOr`, `splitList`), builds `relay.Relay`, runs the HTTP server, shuts down on SIGINT/SIGTERM. If HTTP `Shutdown` fails or times out, `run` returns and the deferred `Close` runs while a handler may still be active.
- `relay/relay.go` — `Relay` owns a buffered queue and N workers. `Start` launches the workers, `Submit` enqueues without blocking (`ErrQueueFull` when full), `Close` closes the queue and waits. `deliver` posts to each subscriber in turn; `post(ctx, url, body)` makes one HTTP request. A failure is logged and dropped.
- `server/server.go` — the HTTP handler. It depends on the small `Submitter` interface, generates the event id (`newID`), and replies `202 {"id": ...}`. It maps `ErrQueueFull` to 503 and other errors to 500.
- Tests: `relay/relay_test.go` (an `httptest` subscriber `recorder` that decodes the body into `Event` and captures no headers, `quietLogger`) and `server/server_test.go` (`fakeSubmitter`, a `post` helper). Existing relay tests assert on subscriber state immediately after `Close()`, so `Close` must wait for all deliveries. Run with `go test -race ./...`.

Follow the existing style: short doc comments on exported identifiers, `log/slog` for logging, small tests with `httptest`.

## Task 1: Retries with per-subscriber delivery

Files: `relay/relay.go`, `main.go`, `relay/relay_test.go`.

**`relay.Config`** gains `MaxAttempts`, `BaseDelay` and `MaxInFlight`. In `New`: treat `MaxAttempts < 1` as 1; treat `MaxInFlight < 1` as a default of 4096; copy the supplied `http.Client` and set `CheckRedirect` on the copy to return `http.ErrUseLastResponse`, so the caller's client is not mutated and the relay never follows redirects. Document the semantics in the field comments (`MaxAttempts` counts the first try).

**`Relay`** gains a `deliveries sync.WaitGroup`, a semaphore (a buffered channel of `MaxInFlight`), and the relay context with its cancel function. `Start(ctx)` creates the context with `context.WithCancel(ctx)` and stores it; the attempt loop and the semaphore wait read cancellation from it.

**Worker loop.** `deliver` marshals the event, then for each subscriber acquires a semaphore slot (a `select` against the relay context's `Done()`; on cancellation log the delivery as abandoned and stop) and starts a goroutine (`deliveries.Add(1)` before `go`; do not use `WaitGroup.Go`, which doesn't exist in Go 1.24). The goroutine releases the slot and calls `deliveries.Done()` when finished. `deliver` returns without waiting for the goroutines.

**`Close`.** Close the queue, wait for the workers (`wg`), then wait for `deliveries` with no limit, then call the context's cancel function to release it. Task 2 adds the timeout. `Close` must be safe if `Start` was never called (`TestSubmitReportsFullQueue` builds a relay without starting it): do not dereference a nil cancel function.

**Attempt loop** (a new method, for example `deliverTo`, per subscriber):
- Up to `MaxAttempts` iterations. Each calls `post` once.
- `post` builds a new request with `http.NewRequestWithContext` and a new `bytes.NewReader(body)` per call, which the existing code already does. Add: drain the body with `io.Copy(io.Discard, resp.Body)` before closing, and treat anything outside 2xx as failure.
- `post` must tell the loop whether the failure is retryable. Return a small error type or a `(retryable bool, err error)` pair. Retryable: a transport error (including timeouts), status 5xx, status 429. Not retryable: any other non-2xx status, including 3xx now that redirects are not followed.
- After a failed retryable attempt that isn't the last, sleep `BaseDelay << (attempt-1)` using a `time.NewTimer` and a `select` against the relay context's `Done()`. Stop the timer when the context wins. If the context is cancelled, log the delivery as abandoned and return.
- Log each failed attempt at warn level with the event id, subscriber, attempt number and error. Log the final failure with the attempt count. Keep the existing "delivered" info log on success.

Do not add header forwarding here; Task 3 adds the idempotency key and the `post` change that carries it.

**`main.go`.** Read `RELAY_MAX_ATTEMPTS` (default 6), `RELAY_RETRY_BASE_DELAY_MS` (default 1000) and `RELAY_MAX_IN_FLIGHT` (default 4096) with `envInt`, converting the delay to a `time.Duration`, and pass them in `relay.Config`.

**Tests** (in `relay/relay_test.go`; use base delays of a few milliseconds unless a test says otherwise). The existing `recorder` can be extended or a small second handler used:
- A subscriber failing with 500 twice and then succeeding receives the event three times in total. Verify: the request count on the test server and the final delivery.
- A subscriber returning 400 is called exactly once. A subscriber returning 429 is retried.
- A subscriber returning 302 is called once and is not followed (assert the redirect target gets no request).
- A subscriber slower than the `http.Client` timeout is retried (use a short client timeout in the test).
- With `MaxAttempts: 3` and an always-failing subscriber, exactly three attempts are made, and the gaps between attempts are about `base`, then `2×base`. Check with a base delay large enough to measure and a tolerance, not exact equality.
- Isolation: a single worker, one subscriber that blocks the first delivery until released, and one healthy subscriber. Submit two events. The healthy subscriber must receive both before the blocked delivery is released. This fails under inline retry in the worker and under any design where the worker waits for all subscribers.
- Bounding: with `MaxInFlight: 1`, one subscriber holding its delivery open, and a queue of size 1, a second and third `Submit` end with `ErrQueueFull`. Release the subscriber and `Close`.
- `Close` returns only after retrying deliveries finish, so the existing tests keep passing unchanged apart from the `Submit` signature (Task 3).

Verify: `go test -race ./...`.

## Task 2: Graceful and safe shutdown

Files: `relay/relay.go`, `server/server.go`, `main.go`, `relay/relay_test.go`, `server/server_test.go`.

- `Config` gains `DrainTimeout time.Duration` (zero means wait without limit).
- Add `ErrClosed` next to `ErrQueueFull`. `Relay` gains a mutex and a `closed` flag.
- `Submit` takes the mutex, returns `ErrClosed` if the relay is closed, and otherwise does its non-blocking enqueue while still holding the lock. Defer the unlock so no path can leave it held. Task 3 reuses this mutex for the key store.
- `Close` sets `closed` under the mutex, then closes the queue (so a concurrent `Submit` can never send on the closed channel), waits for the workers, then waits for the deliveries. When `DrainTimeout > 0` and it expires, call the cancel function so sleeping retries and semaphore waits abort and are logged as abandoned, then wait for the deliveries to return.
- `server.go`: map `ErrClosed` to 503 together with `ErrQueueFull`.
- `main.go` sets `DrainTimeout` to 10 seconds.
- Tests:
  - With an always-failing subscriber and a large base delay, `Close` returns about when `DrainTimeout` expires, not after the backoff delay.
  - `Submit` after `Close` returns `ErrClosed` and does not panic.
  - Many goroutines calling `Submit` while another calls `Close`, under `-race`: no panic and every call returns nil, `ErrQueueFull` or `ErrClosed`.
  - Server: an `ErrClosed` from the submitter gives 503. The existing `fakeSubmitter.err` field covers this.

Verify: `go test -race ./...`.

## Task 3: Idempotency end-to-end

Files: `relay/relay.go`, `server/server.go`, `relay/relay_test.go`, `server/server_test.go`.

**`relay.Event`** gains `IdempotencyKey string` with the JSON tag `json:"-"`, so it is never in the delivered body or decoded from it.

**Forwarding.** `post` currently receives only the URL and the marshalled body. Change it (and the attempt loop that calls it) to also receive the key, and set the `Idempotency-Key` header on the request when the key is non-empty, on every attempt including retries.

**`Relay`** gains a `map[string]string` from key to event id, created in `New`, guarded by the mutex Task 2 added.

**`Submit`** changes to return `(string, error)`:
- Closed relay: `ErrClosed`, as in Task 2.
- Empty key: enqueue as before and return the event's id.
- Non-empty key: if the key is present, return the stored id with a nil error and enqueue nothing. Otherwise store the key with `e.ID`, attempt the non-blocking enqueue, and if it returns `ErrQueueFull` delete the key again before unlocking.
- Return the event's own id on a first submit and the stored id on a duplicate.

**`server.Submitter`** changes to `Submit(relay.Event) (string, error)`. The handler reads `Idempotency-Key`, trims whitespace, rejects a key longer than 255 bytes with 400, and stores the key on the event (empty means absent). It responds with the id returned by `Submit`, not the one it generated, so a duplicate returns the original. Error handling is otherwise unchanged. Update the doc comment on `New`.

**Tests:**
- `relay`:
  - A duplicate key delivers once and the second `Submit` returns the first id.
  - Two concurrent submits with the same key (many goroutines, under `-race`) deliver once.
  - A key is released when `Submit` returns `ErrQueueFull`, so a later submit with the same key is accepted.
  - The key arrives as a header on every attempt, including retries. To assert it is absent from the JSON body, use a subscriber handler that records request headers and the raw body (or decodes into `map[string]any`). The existing `recorder` decodes into `Event`, where `json:"-"` makes an absence check always pass.
  - Events without a key are not deduplicated.
- `server`: update `fakeSubmitter` to the new signature and give it a way to return a chosen id; the header is passed to `Submit` on the event; a duplicate response carries the id `Submit` returned; a whitespace-only key counts as no key; a 256-byte key gets 400 and a 255-byte key is accepted.
- Update the existing call sites in `relay_test.go` to the new `Submit` signature.

Verify: `go test -race ./...`.

## Task 4: README update

File: `README.md`. Add the three new env vars to the table. Correct the `RELAY_WORKERS` row (dispatchers, not concurrent deliveries) and the `RELAY_QUEUE_SIZE` row, and the 503 line (it also applies when the in-flight bound is full, and after shutdown begins). Replace "A failed delivery is logged and dropped. There are no retries." with the retry behavior: which responses are retried, that redirects are not followed and count as failure, the backoff schedule at defaults, at-least-once delivery, no ordering guarantee, and that events still retrying are lost on restart. Add a short idempotency description: the `Idempotency-Key` header on `POST /events`, the duplicate behavior, the 255-byte limit, forwarding to subscribers, and the limits (in-memory, never evicted). Tell subscribers what to deduplicate on: the event `id` in the body for relay retries, and the forwarded `Idempotency-Key` for producer retries, including across relay restarts.

## Task 5: Final verification

Run the repository's `go test -race ./...`, then the `/kk:test`, `/kk:document`, `/kk:review-code` (language: Go) and `/kk:review-spec` skills as listed in `tasks.md`. Evidence is sufficient when the new tests pass under `-race`, and the review-spec pass finds the design and code in agreement. `Submit` is called only from `server/server.go` and the two test files, so broader verification is not expected.
