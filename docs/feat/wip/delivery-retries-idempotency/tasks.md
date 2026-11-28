# Tasks: Delivery retries and idempotency keys

> Design: [./design.md](./design.md)
> Implementation: [./implementation.md](./implementation.md)
> Status: pending
> Created: 2026-11-28
> Not Doing: persistence across restarts, key TTL/eviction, dead-letter queue or retry API, timer-based re-enqueue scheduler, per-subscriber retry config, ordering guarantees, Retry-After handling and max backoff, matching reused keys against the request body

## Task 1: Retries with per-subscriber delivery
- **Status:** done
- **Depends on:** —
- **Size:** M
- **Can run in parallel with:** —
- **Docs:** [implementation.md#task-1-retries-with-per-subscriber-delivery](./implementation.md#task-1-retries-with-per-subscriber-delivery)

### Subtasks
- [x] 1.1 In `relay/relay.go`, add `MaxAttempts`, `BaseDelay` and `MaxInFlight` to `Config` (defaults: attempts below 1 become 1, in-flight below 1 becomes 4096 — raised from 256 by user decision 2026-11-28); copy the supplied `http.Client` with `CheckRedirect` returning `http.ErrUseLastResponse`
- [x] 1.2 Add to `Relay` a `deliveries` WaitGroup, an in-flight semaphore, and a relay context created in `Start` with its cancel function; update `Close` to wait for the workers, then for all deliveries with no limit, then cancel the context (safe when `Start` was never called)
- [x] 1.3 Change `deliver` to acquire a semaphore slot per subscriber (abort on context cancellation) and start one goroutine per subscriber (`Add(1)` then `go`, no `WaitGroup.Go`) running a new per-subscriber attempt loop, without waiting for them
- [x] 1.4 Update `post` to drain and close the response body, treat non-2xx as failure, and report whether the failure is retryable (transport error, timeout, 5xx, 429)
- [x] 1.5 Add the backoff sleep (`BaseDelay << (attempt-1)`) as a `time.NewTimer` raced against the relay context's `Done()`, with per-attempt and final-failure logging
- [x] 1.6 In `main.go`, read `RELAY_MAX_ATTEMPTS` (default 6), `RELAY_RETRY_BASE_DELAY_MS` (default 1000) and `RELAY_MAX_IN_FLIGHT` (default 4096, see 1.1) and pass them in `relay.Config`
- [x] 1.7 Tests in `relay/relay_test.go`: retry then success, 400 not retried, 429 retried, 302 not followed, timeout retried, `MaxAttempts` cap with measured `base` then `2×base` gaps, isolation (single worker, one held-open subscriber, two events, healthy subscriber gets both first) and in-flight bounding (`ErrQueueFull` once the bound and queue are full)

### Execution context
- 2026-11-28 — **observed** (base `09df84f`): `Relay.deliver` posts to subscribers sequentially and drops failures; `Close` closes the queue and waits for workers only; `TestSubmitReportsFullQueue` builds an unstarted relay, so `Close`/`New` must not depend on `Start`. Go toolchain 1.26.4, `go.mod` declares 1.24 (no `WaitGroup.Go`). Capy knowledge base not available in this session; no search performed.
- 2026-11-28 — **observed**: implementation.md Task 1 says "a second and third `Submit` end with `ErrQueueFull`" for the bounding test. With one worker, `MaxInFlight: 1` and `QueueSize: 1`, e1 holds the slot, the worker dequeues e2 and blocks on the semaphore, e3 fills the queue, so the 4th `Submit` is the first `ErrQueueFull`. The test follows the tasks.md wording ("`ErrQueueFull` once the bound and queue are full") and waits for each state explicitly. implementation.md left unchanged.
- 2026-11-28 — **implementation choice** (within requirement): `Start` derives the relay context with `context.WithCancel` and passes it to workers/deliveries as a parameter; `Relay` stores only the cancel function (implementation.md says "stores it"; the Go profile forbids contexts in structs). Behavior is identical: cancellation still reaches the attempt loop and semaphore wait, and Task 2 needs only the cancel function.
- 2026-11-28 — **verified** (working tree on `09df84f`): `gofmt -l .` clean; `go vet ./...` clean; `go test -race -count=1 ./...` passes (relay: 9 top-level tests incl. 6 new; server unchanged) — count corrected 2026-11-28 after review, was misstated as 10/7. Timing-sensitive tests (`TestMaxAttemptsWithExponentialBackoff`, `TestBlockedSubscriberDoesNotDelayOthers`, `TestInFlightBoundFillsQueue`, `TestTimeoutIsRetried`) pass `-race -count=20`. Mutation check: making `deliver` wait for its delivery goroutines fails `TestBlockedSubscriberDoesNotDelayOthers`. Backoff gaps are asserted in `[base, 2×base)` and `[2×base, 4×base)` with base 100 ms. Limits: real-time timing (no `testing/synctest` on `go 1.24`, no goleak — stdlib-only constraint); the `main.go` env wiring is not covered by a test.
- 2026-11-28 — **observed** (test pitfall): an `httptest` handler waiting on `r.Context().Done()` never sees a client timeout unless it reads the request body first; the server only starts its background connection read after the body is consumed. `TestTimeoutIsRetried` drains the body before waiting.
- 2026-11-28 — **review** (`/kk:review-code` isolated; internal `kk:code-reviewer` + codex via clink, provider OpenAI assumed from PAL's shipped manifest): no P0/P1. codex REQUEST_CHANGES, code-reviewer COMMENT. Corroborated by both: bounding test did not discriminate a missing semaphore; no retry test checked the retried body; unbounded response drain; cancelled in-flight request logged as `delivery failed`. codex only: redirect test target counted only decodable bodies (a followed 302 is a bodyless GET); malformed-`Location` 3xx and status 600–999 retried; test count misstated; design capacity assumption (below).
- 2026-11-28 — **fixed and verified**: drain bounded to 64 KiB (`maxDrainBytes`); 5xx retry class bounded to `< 600`; `deliverTo` logs `delivery abandoned` when the context is cancelled after a failed attempt; `deliver` checks `ctx.Err()` before acquiring a slot and logs every skipped subscriber as abandoned. Tests: `scripted` records each request's event id and `TestRetriesByStatus` asserts every attempt carried `e1` (plus a 600 case); redirect target counts at handler entry; `TestInFlightBoundFillsQueue` asserts nothing is delivered while the slot is held and e1–e3 arrive after release; new `TestCancelAbandonsDelivery` (sleeping retry and in-flight request). `go vet` clean, `go test -race -count=1 ./...` passes (relay: 10 top-level tests incl. 7 new); the 7 timing-sensitive/new tests pass `-race -count=20`. Mutations each killed: semaphore removed, redirects followed, empty body on retry, 6xx retried, cancel classified as failure.
- 2026-11-28 — **follow-up review** (both reviewers, on the fixed diff): earlier findings resolved except the two user-decision items below. Both found one defect introduced by the cancellation fix — `deliver` could take a slot, then see cancellation and return without releasing it — and that the "sleeping retry" cancel case could cancel before the 500 and never reach backoff. codex additionally: retry test checked only the event id. Internal reviewer raised the capacity item below to P2 (design defect, code follows spec). codex also noted a stalled body after headers is bounded only by `Client.Timeout`; not changed — same exposure as stalled headers in base (`main.go` sets 10 s; a nil `Config.Client` means `http.DefaultClient` with no timeout either way).
- 2026-11-28 — **fixed and verified**: `deliver` abandons only when no slot was acquired (a slot taken as ctx is cancelled goes to a delivery that fails fast, logs abandoned, releases it); `TestRetriesByStatus` compares ID, type and payload on every attempt; `TestInFlightBoundFillsQueue` asserts e1, e2 and e3 each arrive exactly once after release (sorted-slice comparison, added after the final focused review noted a map would miss duplicates); `TestCancelAbandonsDelivery` sleeping case waits for the retry warning before cancelling and bounds `Close` with a 5 s deadline. `go vet` clean; `go test -race -count=1 ./...` passes; 7 timing-sensitive/new tests pass `-race -count=20`. Mutations each killed: semaphore removed, `CheckRedirect` removed, empty body on retry, id-only body on retry, 6xx retried, cancel classified as failure, sleep select ignoring cancel. The slot-leak race window is not deterministically testable; verified by source.
- 2026-11-28 — **resolved: accepted by user 2026-11-28** (was: unresolved, needs user decision): a 3xx whose `Location` does not parse is returned by `Client.Do` as an error before `CheckRedirect` runs (Go `net/http/client.go` ~650), so it is retried like a transport error (up to `MaxAttempts` POSTs) instead of failing permanently as design.md assumption 5 states. Detecting it needs either matching the stdlib error text or wrapping the transport to capture the last response. Left as `TODO` in `relay.post`. Next action: accept as a documented edge case or approve a transport wrapper; verify with a test serving `302` + `Location: "http://[::1"`.
- 2026-11-28 — **resolved: user chose to raise the default to 4096 on 2026-11-28** (was: unresolved, needs user decision): design.md assumption 3 ("one subscriber that is down for the full window holds well under 256 deliveries") does not hold at its own stated load: at 50 events/s, deliveries to one down subscriber fill 256 slots in ~5 s of a ~31 s backoff window, after which workers block and producers get 503 (designed backpressure, but reached within the stated load). Code implements the spec's default of 256. Next action: raise the default `RELAY_MAX_IN_FLIGHT` (≈ events/s × window × subscribers) or amend the assumption; README (Task 4) must describe whichever is chosen.
- 2026-11-28 — **accepted decisions** (source: user answer in the implementing session, 2026-11-28): (1) malformed-`Location` 3xx retries accepted as an edge case — `relay.post` TODO replaced by a note, design.md assumption 5 records the exception; (2) default in-flight bound raised from 256 to 4096 (`defaultMaxInFlight`, `main.go`, design.md §Configuration and assumption 3, implementation.md Task 1, subtasks 1.1/1.6). Rationale: 256 filled in about 5 s at the stated 50 events/s peak; 4096 covers about 1,550 per fast-failing down subscriber, but not a subscriber that times out on every attempt (about 4,550 at peak, documented in assumption 3). Verified: `go vet` clean, `go test -race -count=1 ./...` passes (tests use explicit bounds or the zero-value default; none depends on the default's value).
- 2026-11-28 — **deferred to Task 4** (owner: Task 4 implementer): the README must cover `RELAY_MAX_IN_FLIGHT` default 4096 and its degraded mode, statuses 600–999 being permanent, redirects (including 307/308) not followed, the malformed-`Location` retry edge case, the Error-level final-failure log, and per-subscriber concurrency (no ordering). Verify against design.md §Configuration and assumptions 3 and 5.
- 2026-11-28 — **deferred to Task 2** (owner: Task 2 implementer): when adding `DrainTimeout`, bound `wg.Wait()` too, not only `deliveries.Wait()` — workers can be blocked on the semaphore while retries sleep, so a timeout around `deliveries.Wait()` alone would not bound `Close`. Verify with the Task 2 drain-timeout test using `MaxInFlight: 1` and two queued events.

## Task 2: Graceful and safe shutdown
- **Status:** pending
- **Depends on:** Task 1
- **Size:** M
- **Can run in parallel with:** —
- **Docs:** [implementation.md#task-2-graceful-and-safe-shutdown](./implementation.md#task-2-graceful-and-safe-shutdown)

### Subtasks
- [ ] 2.1 In `relay/relay.go`, add `DrainTimeout` to `Config`, `ErrClosed`, and a mutex plus `closed` flag on `Relay`; make `Submit` take the mutex (deferred unlock), return `ErrClosed` when closed, and enqueue while holding the lock
- [ ] 2.2 Update `Close` to set `closed` under the mutex before closing the queue, and on `DrainTimeout` expiry cancel the relay context so sleeping retries and semaphore waits abort and are logged as abandoned
- [ ] 2.3 In `server/server.go`, map `ErrClosed` to 503 together with `ErrQueueFull`; set `DrainTimeout` to 10 seconds in `main.go`
- [ ] 2.4 Tests: `Close` returns about when `DrainTimeout` expires rather than after the backoff delay; `Submit` after `Close` returns `ErrClosed`; concurrent `Submit` calls racing `Close` under `-race` never panic; the server returns 503 for `ErrClosed`

## Task 3: Idempotency end-to-end
- **Status:** pending
- **Depends on:** Task 1, Task 2
- **Size:** M
- **Can run in parallel with:** —
- **Docs:** [implementation.md#task-3-idempotency-end-to-end](./implementation.md#task-3-idempotency-end-to-end)

### Subtasks
- [ ] 3.1 In `relay/relay.go`, add `Event.IdempotencyKey` (`json:"-"`) and a key-to-id map on `Relay` guarded by the Task 2 mutex; change `post` and the attempt loop to carry the key and set the `Idempotency-Key` header on every attempt
- [ ] 3.2 Change `Submit` to return `(string, error)`: after the closed check, with a key return the stored id for a duplicate, otherwise reserve the key and enqueue under the lock, releasing the key on `ErrQueueFull`
- [ ] 3.3 In `server/server.go`, change `Submitter` to the new signature, read and trim the `Idempotency-Key` header onto the event, reject keys over 255 bytes with 400, and respond with the id `Submit` returns
- [ ] 3.4 Relay tests: duplicate delivers once and returns the original id, concurrent duplicates deliver once under `-race`, key released on a full queue, header forwarded on every attempt, absence from the body asserted with a handler that records headers and the raw body, no-key events not deduplicated
- [ ] 3.5 Server tests: update `fakeSubmitter` and the existing relay test call sites to the new signature; header passed to `Submit`, duplicate response carries the returned id, whitespace-only key treated as absent, 255-byte key accepted and 256-byte key rejected with 400

## Task 4: README update
- **Status:** pending
- **Depends on:** Task 1, Task 2, Task 3
- **Size:** S
- **Can run in parallel with:** —
- **Docs:** [implementation.md#task-4-readme-update](./implementation.md#task-4-readme-update)

### Subtasks
- [ ] 4.1 In `README.md`, add the three new env vars, correct the `RELAY_WORKERS` and `RELAY_QUEUE_SIZE` rows and the 503 line, and replace the "no retries" sentence with the retry behavior (retried responses, redirects not followed, backoff at defaults, at-least-once, no ordering, lost on restart)
- [ ] 4.2 Document `Idempotency-Key` on `POST /events`: duplicate behavior, the 255-byte limit, forwarding, the in-memory never-evicted limits, and what subscribers should deduplicate on (body `id` for relay retries, forwarded key for producer retries including across restarts)

## Task 5: Final verification
- **Status:** pending
- **Depends on:** Task 1, Task 2, Task 3, Task 4
- **Size:** S
- **Can run in parallel with:** —

### Subtasks
- [ ] 5.1 Run `/kk:test` for retry, bounding, shutdown and idempotency behavior plus `go test -race ./...`
- [ ] 5.2 Run `/kk:document` skill to update any relevant docs
- [ ] 5.3 Run `/kk:review-code` skill with the project language input (Go) to review the implementation
- [ ] 5.4 Run `/kk:review-spec` skill to verify implementation matches design and implementation docs
- [ ] 5.5 In case any outstanding, non-blocking, tasks are present - ask user on how they'd prefer to follow up on those, for example by creating follow-up github issues or recording follow-up in some other way.
- [ ] 5.6 Move completed feature docs from `docs/feat/wip/` to `docs/feat/done`, updating all the markdown references

## Dependency Graph

```
Task 1 ─→ Task 2 ─→ Task 3 ─→ Task 4 ─→ Task 5
```
