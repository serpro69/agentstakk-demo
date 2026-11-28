# Tasks: Delivery retries and idempotency keys

> Design: [./design.md](./design.md)
> Implementation: [./implementation.md](./implementation.md)
> Status: pending
> Created: 2026-11-28
> Not Doing: persistence across restarts, key TTL/eviction, dead-letter queue or retry API, timer-based re-enqueue scheduler, per-subscriber retry config, ordering guarantees, Retry-After handling and max backoff, matching reused keys against the request body

## Task 1: Retries with per-subscriber delivery
- **Status:** pending
- **Depends on:** —
- **Size:** M
- **Can run in parallel with:** —
- **Docs:** [implementation.md#task-1-retries-with-per-subscriber-delivery](./implementation.md#task-1-retries-with-per-subscriber-delivery)

### Subtasks
- [ ] 1.1 In `relay/relay.go`, add `MaxAttempts`, `BaseDelay` and `MaxInFlight` to `Config` (defaults: attempts below 1 become 1, in-flight below 1 becomes 256); copy the supplied `http.Client` with `CheckRedirect` returning `http.ErrUseLastResponse`
- [ ] 1.2 Add to `Relay` a `deliveries` WaitGroup, an in-flight semaphore, and a relay context created in `Start` with its cancel function; update `Close` to wait for the workers, then for all deliveries with no limit, then cancel the context (safe when `Start` was never called)
- [ ] 1.3 Change `deliver` to acquire a semaphore slot per subscriber (abort on context cancellation) and start one goroutine per subscriber (`Add(1)` then `go`, no `WaitGroup.Go`) running a new per-subscriber attempt loop, without waiting for them
- [ ] 1.4 Update `post` to drain and close the response body, treat non-2xx as failure, and report whether the failure is retryable (transport error, timeout, 5xx, 429)
- [ ] 1.5 Add the backoff sleep (`BaseDelay << (attempt-1)`) as a `time.NewTimer` raced against the relay context's `Done()`, with per-attempt and final-failure logging
- [ ] 1.6 In `main.go`, read `RELAY_MAX_ATTEMPTS` (default 6), `RELAY_RETRY_BASE_DELAY_MS` (default 1000) and `RELAY_MAX_IN_FLIGHT` (default 256) and pass them in `relay.Config`
- [ ] 1.7 Tests in `relay/relay_test.go`: retry then success, 400 not retried, 429 retried, 302 not followed, timeout retried, `MaxAttempts` cap with measured `base` then `2×base` gaps, isolation (single worker, one held-open subscriber, two events, healthy subscriber gets both first) and in-flight bounding (`ErrQueueFull` once the bound and queue are full)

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
