package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type recorder struct {
	mu     sync.Mutex
	events []Event
	status int
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var e Event
	if err := json.NewDecoder(r.Body).Decode(&e); err == nil {
		rec.mu.Lock()
		rec.events = append(rec.events, e)
		rec.mu.Unlock()
	}
	if rec.status != 0 {
		w.WriteHeader(rec.status)
	}
}

func (rec *recorder) received() []Event {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]Event(nil), rec.events...)
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestDeliversToEverySubscriber(t *testing.T) {
	a, b := &recorder{}, &recorder{}
	sa, sb := httptest.NewServer(a), httptest.NewServer(b)
	defer sa.Close()
	defer sb.Close()

	r := New(Config{Subscribers: []string{sa.URL, sb.URL}, Workers: 2, QueueSize: 8, Logger: quietLogger()})
	r.Start(context.Background())
	if err := r.Submit(Event{ID: "e1", Type: "order.created"}); err != nil {
		t.Fatal(err)
	}
	r.Close()

	for name, rec := range map[string]*recorder{"a": a, "b": b} {
		got := rec.received()
		if len(got) != 1 || got[0].ID != "e1" {
			t.Errorf("subscriber %s received %+v, want one event e1", name, got)
		}
	}
}

func TestFailingSubscriberDoesNotBlockOthers(t *testing.T) {
	bad, good := &recorder{status: http.StatusInternalServerError}, &recorder{}
	sb, sg := httptest.NewServer(bad), httptest.NewServer(good)
	defer sb.Close()
	defer sg.Close()

	r := New(Config{Subscribers: []string{sb.URL, sg.URL}, QueueSize: 1, Logger: quietLogger()})
	r.Start(context.Background())
	if err := r.Submit(Event{ID: "e1", Type: "order.created"}); err != nil {
		t.Fatal(err)
	}
	r.Close()

	if got := good.received(); len(got) != 1 {
		t.Errorf("healthy subscriber received %d events, want 1", len(got))
	}
}

// scripted answers the nth request with statuses[n], repeating the last status
// once the script runs out, and records when each request arrived and the
// event its body carried.
type scripted struct {
	mu       sync.Mutex
	statuses []int
	arrivals []time.Time
	events   []Event
}

func (s *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var e Event
	json.NewDecoder(r.Body).Decode(&e) // a missing or broken body leaves e zero
	s.mu.Lock()
	n := len(s.arrivals)
	s.arrivals = append(s.arrivals, time.Now())
	s.events = append(s.events, e)
	s.mu.Unlock()
	w.WriteHeader(s.statuses[min(n, len(s.statuses)-1)])
}

func (s *scripted) calls() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.arrivals...)
}

func (s *scripted) received() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

// syncBuffer is a bytes.Buffer safe for the concurrent writes of delivery goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// blocking holds its first request open until release is closed and answers
// every later request immediately.
type blocking struct {
	recorder
	first   sync.Once
	started chan struct{}
	release chan struct{}
	freed   sync.Once
}

func newBlocking() *blocking {
	return &blocking{started: make(chan struct{}), release: make(chan struct{})}
}

func (b *blocking) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	first := false
	b.first.Do(func() { first = true })
	if first {
		close(b.started)
		<-b.release
	}
	b.recorder.ServeHTTP(w, r)
}

// unblock releases the held request. It is safe to call more than once, so
// tests can defer it to keep a failing test from hanging in Server.Close.
func (b *blocking) unblock() { b.freed.Do(func() { close(b.release) }) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRetriesByStatus(t *testing.T) {
	tests := []struct {
		name     string
		statuses []int
		want     int // requests the subscriber receives
	}{
		{name: "5xx retried until success", statuses: []int{500, 500, 200}, want: 3},
		{name: "429 retried", statuses: []int{429, 200}, want: 2},
		{name: "400 not retried", statuses: []int{400}, want: 1},
		{name: "status above 5xx not retried", statuses: []int{600}, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub := &scripted{statuses: tt.statuses}
			srv := httptest.NewServer(sub)
			defer srv.Close()

			r := New(Config{Subscribers: []string{srv.URL}, QueueSize: 1, MaxAttempts: 5, BaseDelay: time.Millisecond, Logger: quietLogger()})
			r.Start(context.Background())
			want := Event{ID: "e1", Type: "order.created", Payload: json.RawMessage(`{"order":42}`)}
			if err := r.Submit(want); err != nil {
				t.Fatal(err)
			}
			r.Close()

			got := sub.received()
			if len(got) != tt.want {
				t.Fatalf("subscriber received %d requests, want %d", len(got), tt.want)
			}
			for i, e := range got {
				if e.ID != want.ID || e.Type != want.Type || string(e.Payload) != string(want.Payload) {
					t.Errorf("request %d carried %+v, want %+v", i+1, e, want)
				}
			}
		})
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	// Count at handler entry: a followed 302 arrives as a bodyless GET.
	var targetCalls atomic.Int32
	st := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls.Add(1) }))
	defer st.Close()
	var calls atomic.Int32
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, st.URL, http.StatusFound)
	}))
	defer redirector.Close()

	r := New(Config{Subscribers: []string{redirector.URL}, QueueSize: 1, MaxAttempts: 3, BaseDelay: time.Millisecond, Logger: quietLogger()})
	r.Start(context.Background())
	if err := r.Submit(Event{ID: "e1", Type: "order.created"}); err != nil {
		t.Fatal(err)
	}
	r.Close()

	if got := calls.Load(); got != 1 {
		t.Errorf("redirecting subscriber received %d requests, want 1", got)
	}
	if got := targetCalls.Load(); got != 0 {
		t.Errorf("redirect target received %d requests, want 0", got)
	}
}

func TestTimeoutIsRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			// The server only notices the client hanging up, and cancels the
			// request context, once the body has been read.
			io.Copy(io.Discard, r.Body)
			<-r.Context().Done() // outlast the client timeout
		}
	}))
	defer srv.Close()

	r := New(Config{
		Subscribers: []string{srv.URL},
		QueueSize:   1,
		MaxAttempts: 3,
		BaseDelay:   time.Millisecond,
		Client:      &http.Client{Timeout: 50 * time.Millisecond},
		Logger:      quietLogger(),
	})
	r.Start(context.Background())
	if err := r.Submit(Event{ID: "e1", Type: "order.created"}); err != nil {
		t.Fatal(err)
	}
	r.Close()

	if got := calls.Load(); got != 2 {
		t.Errorf("subscriber received %d requests, want 2 (timeout, then success)", got)
	}
}

func TestMaxAttemptsWithExponentialBackoff(t *testing.T) {
	const base = 100 * time.Millisecond
	sub := &scripted{statuses: []int{500}}
	srv := httptest.NewServer(sub)
	defer srv.Close()

	r := New(Config{Subscribers: []string{srv.URL}, QueueSize: 1, MaxAttempts: 3, BaseDelay: base, Logger: quietLogger()})
	r.Start(context.Background())
	if err := r.Submit(Event{ID: "e1", Type: "order.created"}); err != nil {
		t.Fatal(err)
	}
	r.Close()

	got := sub.calls()
	if len(got) != 3 {
		t.Fatalf("subscriber received %d requests, want 3", len(got))
	}
	// Each gap is at least the backoff delay; the upper bounds tell base and
	// 2×base apart while leaving room for scheduling noise.
	if gap := got[1].Sub(got[0]); gap < base || gap >= 2*base {
		t.Errorf("first gap = %v, want about %v", gap, base)
	}
	if gap := got[2].Sub(got[1]); gap < 2*base || gap >= 4*base {
		t.Errorf("second gap = %v, want about %v", gap, 2*base)
	}
}

func TestBlockedSubscriberDoesNotDelayOthers(t *testing.T) {
	blocked, healthy := newBlocking(), &recorder{}
	sb, sh := httptest.NewServer(blocked), httptest.NewServer(healthy)
	defer sb.Close()
	defer sh.Close()
	defer blocked.unblock()

	r := New(Config{Subscribers: []string{sb.URL, sh.URL}, Workers: 1, QueueSize: 2, Logger: quietLogger()})
	r.Start(context.Background())
	for _, id := range []string{"e1", "e2"} {
		if err := r.Submit(Event{ID: id, Type: "order.created"}); err != nil {
			t.Fatal(err)
		}
	}

	waitFor(t, "healthy subscriber to receive both events", func() bool { return len(healthy.received()) == 2 })
	blocked.unblock()
	r.Close()

	if got := blocked.received(); len(got) != 2 {
		t.Errorf("blocked subscriber received %d events after release, want 2", len(got))
	}
}

func TestInFlightBoundFillsQueue(t *testing.T) {
	held := newBlocking()
	srv := httptest.NewServer(held)
	defer srv.Close()
	defer held.unblock()

	r := New(Config{Subscribers: []string{srv.URL}, Workers: 1, QueueSize: 1, MaxInFlight: 1, Logger: quietLogger()})
	r.Start(context.Background())

	if err := r.Submit(Event{ID: "e1"}); err != nil {
		t.Fatal(err)
	}
	<-held.started // e1 holds the only in-flight slot
	if err := r.Submit(Event{ID: "e2"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "worker to take e2 and wait for a slot", func() bool { return len(r.queue) == 0 })
	if err := r.Submit(Event{ID: "e3"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Submit(Event{ID: "e4"}); err != ErrQueueFull {
		t.Fatalf("Submit with in-flight bound and queue full = %v, want ErrQueueFull", err)
	}
	// Without the bound, e2 and e3 would be delivered while e1 is held.
	time.Sleep(50 * time.Millisecond)
	if got := held.received(); len(got) != 0 {
		t.Fatalf("subscriber received %+v while the only slot was held, want nothing", got)
	}

	held.unblock()
	r.Close()
	var ids []string
	for _, e := range held.received() {
		ids = append(ids, e.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"e1", "e2", "e3"}) {
		t.Errorf("subscriber received %v after release, want e1, e2 and e3 once each", ids)
	}
}

func TestCancelAbandonsDelivery(t *testing.T) {
	tests := []struct {
		name        string
		maxAttempts int
		hold        bool // hold the request open instead of answering 500
	}{
		{name: "sleeping retry", maxAttempts: 3},
		{name: "in-flight request", maxAttempts: 1, hold: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			started := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body) // lets the server notice the client hanging up
				started <- struct{}{}
				if tt.hold {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(http.StatusInternalServerError)
			}))
			defer srv.Close()

			var logs syncBuffer
			r := New(Config{
				Subscribers: []string{srv.URL},
				QueueSize:   1,
				MaxAttempts: tt.maxAttempts,
				BaseDelay:   time.Hour,
				Logger:      slog.New(slog.NewTextHandler(&logs, nil)),
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r.Start(ctx)
			if err := r.Submit(Event{ID: "e1", Type: "order.created"}); err != nil {
				t.Fatal(err)
			}
			<-started
			if !tt.hold {
				// The warning is logged just before the backoff timer starts.
				waitFor(t, "first attempt to fail", func() bool { return strings.Contains(logs.String(), "delivery attempt failed") })
			}
			cancel()

			closed := make(chan struct{})
			go func() {
				r.Close()
				close(closed)
			}()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("Close did not return after cancel")
			}
			out := logs.String()
			if !strings.Contains(out, "delivery abandoned") || strings.Contains(out, "delivery failed") {
				t.Errorf("logs = %q, want the delivery logged as abandoned, not failed", out)
			}
		})
	}
}

func TestSubmitReportsFullQueue(t *testing.T) {
	r := New(Config{QueueSize: 1, Logger: quietLogger()}) // not started: nothing drains the queue
	if err := r.Submit(Event{ID: "e1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Submit(Event{ID: "e2"}); err != ErrQueueFull {
		t.Fatalf("second Submit = %v, want ErrQueueFull", err)
	}
}
