// Package relay forwards events from producers to subscriber endpoints.
package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// ErrQueueFull is returned by Submit when the relay cannot accept more events.
var ErrQueueFull = errors.New("relay: queue full")

const (
	defaultMaxInFlight = 4096
	maxDrainBytes      = 64 << 10 // larger bodies are closed unread; the connection is not reused
)

// Event is a message accepted from a producer.
type Event struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Relay queues events and delivers each one to every subscriber.
type Relay struct {
	client      *http.Client
	subscribers []string
	queue       chan Event
	workers     int
	maxAttempts int
	baseDelay   time.Duration
	inFlight    chan struct{} // semaphore bounding concurrent deliveries
	logger      *slog.Logger
	wg          sync.WaitGroup // workers
	deliveries  sync.WaitGroup // per-subscriber delivery goroutines
	cancel      context.CancelFunc
}

// Config configures a Relay.
type Config struct {
	Subscribers []string      // subscriber URLs; each event is POSTed to all of them
	Workers     int           // workers dispatching queued events to subscribers
	QueueSize   int           // events buffered before Submit returns ErrQueueFull
	MaxAttempts int           // attempts per subscriber, including the first; below 1 means 1
	BaseDelay   time.Duration // delay before the second attempt; doubles each retry
	MaxInFlight int           // concurrent (event, subscriber) deliveries, including ones waiting to retry; below 1 means 4096
	Client      *http.Client  // HTTP client used for deliveries; redirects are never followed
	Logger      *slog.Logger
}

// New returns a Relay. Call Start to begin delivering.
func New(cfg Config) *Relay {
	if cfg.Workers < 1 {
		cfg.Workers = 1
	}
	if cfg.MaxAttempts < 1 {
		cfg.MaxAttempts = 1
	}
	if cfg.MaxInFlight < 1 {
		cfg.MaxInFlight = defaultMaxInFlight
	}
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	// Copy the client so the caller's is not mutated. Following a redirect would
	// turn the POST into a bodyless GET, so the 3xx is returned instead.
	client := *cfg.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Relay{
		client:      &client,
		subscribers: cfg.Subscribers,
		queue:       make(chan Event, cfg.QueueSize),
		workers:     cfg.Workers,
		maxAttempts: cfg.MaxAttempts,
		baseDelay:   cfg.BaseDelay,
		inFlight:    make(chan struct{}, cfg.MaxInFlight),
		logger:      cfg.Logger,
	}
}

// Start launches the delivery workers. They stop when the queue is closed.
// Cancelling ctx aborts in-flight requests and pending retries.
func (r *Relay) Start(ctx context.Context) {
	ctx, r.cancel = context.WithCancel(ctx)
	for range r.workers {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			for e := range r.queue {
				r.deliver(ctx, e)
			}
		}()
	}
}

// Submit queues an event for delivery without blocking.
func (r *Relay) Submit(e Event) error {
	select {
	case r.queue <- e:
		return nil
	default:
		return ErrQueueFull
	}
}

// Close stops accepting events and waits for queued deliveries, including
// their retries, to finish.
func (r *Relay) Close() {
	close(r.queue)
	r.wg.Wait()
	r.deliveries.Wait()
	if r.cancel != nil {
		r.cancel()
	}
}

// deliver starts one delivery goroutine per subscriber and returns without
// waiting for them, so a failing subscriber delays only itself.
func (r *Relay) deliver(ctx context.Context, e Event) {
	body, err := json.Marshal(e)
	if err != nil {
		r.logger.Error("encode event", "id", e.ID, "err", err)
		return
	}
	for i, url := range r.subscribers {
		// Check first: with a slot also free, select would pick at random. A slot
		// taken just as ctx is cancelled is still handed to a delivery, which
		// fails fast, logs it as abandoned and releases the slot.
		acquired := false
		if ctx.Err() == nil {
			select {
			case r.inFlight <- struct{}{}:
				acquired = true
			case <-ctx.Done():
			}
		}
		if !acquired {
			for _, skipped := range r.subscribers[i:] {
				r.logger.Warn("delivery abandoned", "id", e.ID, "subscriber", skipped, "attempts", 0, "err", ctx.Err())
			}
			return
		}
		r.deliveries.Add(1)
		go func() {
			defer r.deliveries.Done()
			defer func() { <-r.inFlight }()
			r.deliverTo(ctx, e.ID, url, body)
		}()
	}
}

// deliverTo posts body to one subscriber, retrying retryable failures with
// exponential backoff up to maxAttempts.
func (r *Relay) deliverTo(ctx context.Context, id, url string, body []byte) {
	for attempt := 1; ; attempt++ {
		retryable, err := r.post(ctx, url, body)
		if err == nil {
			r.logger.Info("delivered", "id", id, "subscriber", url, "attempt", attempt)
			return
		}
		if ctx.Err() != nil {
			r.logger.Warn("delivery abandoned", "id", id, "subscriber", url, "attempts", attempt, "err", ctx.Err())
			return
		}
		if !retryable || attempt >= r.maxAttempts {
			r.logger.Error("delivery failed", "id", id, "subscriber", url, "attempts", attempt, "err", err)
			return
		}
		r.logger.Warn("delivery attempt failed", "id", id, "subscriber", url, "attempt", attempt, "err", err)

		timer := time.NewTimer(r.baseDelay << (attempt - 1))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			r.logger.Warn("delivery abandoned", "id", id, "subscriber", url, "attempts", attempt, "err", ctx.Err())
			return
		}
	}
}

// post makes one delivery attempt. On failure it reports whether the attempt
// may be retried: transport errors (including timeouts), 5xx and 429 are
// retryable; any other non-2xx status is not.
//
// A 3xx whose Location header does not parse is returned by Client.Do as an
// error before CheckRedirect runs, so it is retried like a transport error.
// This is an accepted edge case (design.md, assumption 5).
func (r *Relay) post(ctx context.Context, url string, body []byte) (retryable bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	// Drain so the HTTP/1.x connection can be reused, bounded so a subscriber
	// streaming an endless body cannot hold the delivery slot. A drain error
	// does not change the outcome, which the status already decided.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBytes))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return false, nil
	}
	is5xx := resp.StatusCode >= 500 && resp.StatusCode < 600
	retryable = is5xx || resp.StatusCode == http.StatusTooManyRequests
	return retryable, fmt.Errorf("unexpected status %d", resp.StatusCode)
}
