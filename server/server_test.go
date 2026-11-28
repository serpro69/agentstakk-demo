package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/serpro69/agentstakk-demo/relay"
)

type fakeSubmitter struct {
	events []relay.Event
	err    error
}

func (f *fakeSubmitter) Submit(e relay.Event) error {
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, e)
	return nil
}

func post(h http.Handler, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(body)))
	return w
}

func TestAcceptsEvent(t *testing.T) {
	f := &fakeSubmitter{}
	w := post(New(f), `{"type":"order.created","payload":{"order":42}}`)

	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", w.Code)
	}
	var out struct{ ID string }
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || out.ID == "" {
		t.Fatalf("response %q has no id", w.Body.String())
	}
	if len(f.events) != 1 || f.events[0].ID != out.ID || f.events[0].Type != "order.created" {
		t.Errorf("submitted %+v, want one order.created event with id %s", f.events, out.ID)
	}
}

func TestRejectsInvalidEvents(t *testing.T) {
	for name, body := range map[string]string{
		"bad json":     `{`,
		"missing type": `{"payload":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if w := post(New(&fakeSubmitter{}), body); w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400", w.Code)
			}
		})
	}
}

func TestFullQueueIsUnavailable(t *testing.T) {
	w := post(New(&fakeSubmitter{err: relay.ErrQueueFull}), `{"type":"order.created"}`)
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", w.Code)
	}
}
