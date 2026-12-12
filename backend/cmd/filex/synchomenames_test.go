package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/homename"
)

func TestHomeNamerAsksOncePerIntervalAndKeepsTheLastAnswer(t *testing.T) {
	now := time.Date(2026, 12, 12, 22, 0, 0, 0, time.UTC)
	asked := 0
	var fail bool
	h := &homeNamer{now: func() time.Time { return now }, ask: func(context.Context) (homename.Names, error) {
		asked++
		if fail {
			return nil, errors.New("server away")
		}
		return homename.Names{"docs://users/u1": "Ali"}, nil
	}}
	if h.cached() != nil {
		t.Fatal("nothing asked yet, nothing known")
	}
	if got := h.get(context.Background()); got.Label("docs://users/u1") != "Ali" || asked != 1 {
		t.Fatalf("first answer %v after %d questions", got, asked)
	}
	h.get(context.Background())
	if asked != 1 {
		t.Fatalf("asked %d times within the interval", asked)
	}
	now = now.Add(homeNamesEvery)
	fail = true
	if got := h.get(context.Background()); got.Label("docs://users/u1") != "Ali" || asked != 2 {
		t.Fatalf("a failed question lost the last answer: %v (%d)", got, asked)
	}
	if h.cached().Label("docs://users/u1") != "Ali" {
		t.Fatal("cached lost the last answer")
	}
	var none *homeNamer
	if none.get(context.Background()) != nil || none.cached() != nil {
		t.Fatal("a nil namer names nothing")
	}
}
