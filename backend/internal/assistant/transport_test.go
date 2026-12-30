package assistant

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/brf-tech/filex/backend/internal/netguard"
)

// An address the guard refuses is refused the same way every time: the person
// testing the settings is told at once, not after the waits between retries.
func TestTransport_ARefusedAddressIsNotAskedAgain(t *testing.T) {
	waits := 0
	tr := &transport{
		client:  netguard.Policy{}.APIClient(time.Second),
		retries: 2,
		sleep:   func(context.Context, time.Duration) error { waits++; return nil },
	}
	_, err := tr.do(context.Background(), KindOpenAI, getURL("http://127.0.0.1:9/v1/models", nil))
	if err == nil || !strings.Contains(err.Error(), netguard.ErrPrivateTarget.Error()) {
		t.Fatalf("err = %v, want the guard's refusal", err)
	}
	if waits != 0 {
		t.Fatalf("waited %d times before saying so, want 0", waits)
	}

	// A connection that failed on the way is still asked again.
	tr.client = &http.Client{Transport: failing{}}
	if _, err := tr.do(context.Background(), KindOpenAI, getURL("http://127.0.0.1:9/v1/models", nil)); err == nil {
		t.Fatal("no error from a connection that never opens")
	}
	if waits != 2 {
		t.Fatalf("waited %d times on a failed connection, want 2", waits)
	}
}

type failing struct{}

func (failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, http.ErrServerClosed }
