// Package relay forwards events from producers to subscriber endpoints.
package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
)

// ErrQueueFull is returned by Submit when the relay cannot accept more events.
var ErrQueueFull = errors.New("relay: queue full")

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
	logger      *slog.Logger
	wg          sync.WaitGroup
}

// Config configures a Relay.
type Config struct {
	Subscribers []string     // subscriber URLs; each event is POSTed to all of them
	Workers     int          // concurrent delivery workers
	QueueSize   int          // events buffered before Submit returns ErrQueueFull
	Client      *http.Client // HTTP client used for deliveries
	Logger      *slog.Logger
}

// New returns a Relay. Call Start to begin delivering.
func New(cfg Config) *Relay {
	if cfg.Workers < 1 {
		cfg.Workers = 1
	}
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Relay{
		client:      cfg.Client,
		subscribers: cfg.Subscribers,
		queue:       make(chan Event, cfg.QueueSize),
		workers:     cfg.Workers,
		logger:      cfg.Logger,
	}
}

// Start launches the delivery workers. They stop when the queue is closed.
func (r *Relay) Start(ctx context.Context) {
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

// Close stops accepting events and waits for queued deliveries to finish.
func (r *Relay) Close() {
	close(r.queue)
	r.wg.Wait()
}

func (r *Relay) deliver(ctx context.Context, e Event) {
	body, err := json.Marshal(e)
	if err != nil {
		r.logger.Error("encode event", "id", e.ID, "err", err)
		return
	}
	for _, url := range r.subscribers {
		if err := r.post(ctx, url, body); err != nil {
			r.logger.Warn("delivery failed", "id", e.ID, "subscriber", url, "err", err)
			continue
		}
		r.logger.Info("delivered", "id", e.ID, "subscriber", url)
	}
}

func (r *Relay) post(ctx context.Context, url string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}
