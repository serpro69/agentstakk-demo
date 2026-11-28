// Package server exposes the relay over HTTP.
package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/serpro69/agentstakk-demo/relay"
)

const maxBodyBytes = 1 << 20

// Submitter accepts events for delivery.
type Submitter interface {
	Submit(relay.Event) error
}

// New returns the HTTP handler for the relay API.
//
//	POST /events   {"type": "...", "payload": {...}}  -> 202 {"id": "..."}
//	GET  /healthz                                      -> 200
func New(s Submitter) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /events", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&in); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		if in.Type == "" {
			http.Error(w, "type is required", http.StatusBadRequest)
			return
		}
		e := relay.Event{ID: newID(), Type: in.Type, Payload: in.Payload}
		if err := s.Submit(e); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, relay.ErrQueueFull) {
				status = http.StatusServiceUnavailable
			}
			http.Error(w, err.Error(), status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]string{"id": e.ID})
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
