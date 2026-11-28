package relay

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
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

func TestSubmitReportsFullQueue(t *testing.T) {
	r := New(Config{QueueSize: 1, Logger: quietLogger()}) // not started: nothing drains the queue
	if err := r.Submit(Event{ID: "e1"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Submit(Event{ID: "e2"}); err != ErrQueueFull {
		t.Fatalf("second Submit = %v, want ErrQueueFull", err)
	}
}
