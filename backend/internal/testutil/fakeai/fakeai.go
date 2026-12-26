// Package fakeai is a model server for tests: it speaks OpenAI's API
// (/v1/models, /v1/embeddings, /v1/chat/completions), knows a few subjects,
// and keeps every request it was sent, so a test can say what left the server
// - and that nothing did.
package fakeai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Request is one request as it arrived.
type Request struct {
	Path string
	// Key is the Authorization header.
	Key  string
	Body string
}

// Server is the fake. Change how it answers with Set.
type Server struct {
	srv *httptest.Server
	// URL is what an administrator would type: it ends in /v1.
	URL string

	mu       sync.Mutex
	requests []Request
	behave   Behaviour
}

// Behaviour is how the fake answers.
type Behaviour struct {
	// Status, when set, is answered to every POST, with Words as the error.
	Status int
	Words  string
	// Refuse, when set, is the text whose embedding is refused with 400.
	Refuse string
	// Delay is waited before every POST's answer.
	Delay time.Duration
	// Tags is what the chat model says.
	Tags string
	// OnEmbed, when set, runs before an embeddings answer is written.
	OnEmbed func()
}

// New starts the fake for the length of the test.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{behave: Behaviour{Tags: `["Invoice"]`}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = s.srv.URL + "/v1"
	t.Cleanup(s.srv.Close)
	return s
}

// Set replaces how the fake answers.
func (s *Server) Set(b Behaviour) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.behave = b
}

// Requests is everything it was sent, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Sent is every body it was sent, in one string.
func (s *Server) Sent() string {
	var b strings.Builder
	for _, r := range s.Requests() {
		b.WriteString(r.Body)
		b.WriteByte('\n')
	}
	return b.String()
}

// Forget drops what was kept.
func (s *Server) Forget() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = nil
}

// subjects are the axes of the vectors: a text is about each as often as it
// uses one of the words, so "bill" is near "invoice" and far from "beach".
var subjects = [][]string{
	{"invoice", "bill", "payment", "fatura", "owe"},
	{"holiday", "beach", "vacation", "tatil", "hotel"},
	{"server", "backup", "network", "sunucu", "disk"},
}

// Vector is the fake's embedding of text.
func Vector(text string) []float32 {
	text = strings.ToLower(text)
	v := make([]float32, len(subjects)+1)
	v[len(subjects)] = 0.1 // Something, for a text about none of them.
	for i, words := range subjects {
		for _, w := range words {
			v[i] += float32(strings.Count(text, w))
		}
	}
	return v
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.requests = append(s.requests, Request{Path: r.URL.Path, Key: r.Header.Get("Authorization"), Body: string(body)})
	b := s.behave
	s.mu.Unlock()
	if r.Method == http.MethodPost {
		if b.Delay > 0 {
			select {
			case <-time.After(b.Delay):
			case <-r.Context().Done():
				return
			}
		}
		if b.Status != 0 {
			fail(w, b.Status, b.Words)
			return
		}
	}
	switch r.URL.Path {
	case "/v1/models":
		_, _ = io.WriteString(w, `{"data":[{"id":"fake-embed"},{"id":"fake-chat"}]}`)
	case "/v1/embeddings":
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.Unmarshal(body, &req)
		if b.OnEmbed != nil {
			b.OnEmbed()
		}
		data := make([]map[string]any, 0, len(req.Input))
		for i, text := range req.Input {
			if b.Refuse != "" && strings.Contains(text, b.Refuse) {
				fail(w, http.StatusBadRequest, "this input is not accepted")
				return
			}
			data = append(data, map[string]any{"index": i, "embedding": Vector(text)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	case "/v1/chat/completions":
		w.Header().Set("Content-Type", "text/event-stream")
		for _, choice := range []map[string]any{
			{"delta": map[string]any{"content": b.Tags}, "finish_reason": nil},
			{"delta": map[string]any{}, "finish_reason": "stop"},
		} {
			raw, _ := json.Marshal(map[string]any{"choices": []any{choice}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	default:
		fail(w, http.StatusNotFound, "no such path")
	}
}

func fail(w http.ResponseWriter, status int, words string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": words}})
}
