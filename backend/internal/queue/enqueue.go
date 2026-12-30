package queue

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Fill gives an op that is about to be queued what its caller left out (an id,
// a status, how many attempts), and answers its payload as JSON. What each
// driver does with them is its own. driver is its name, for the error.
func Fill(driver string, op *Op) ([]byte, error) {
	if op.Type == "" {
		return nil, fmt.Errorf("queue/%s: op.Type required", driver)
	}
	if op.MaxAttempts == 0 {
		op.MaxAttempts = DefaultMaxAttempts
	}
	if op.Status == "" {
		op.Status = StatusPending
	}
	if op.ID == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			return nil, err
		}
		op.ID = hex.EncodeToString(b[:])
	}
	payload := op.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("queue/%s: marshal payload: %w", driver, err)
	}
	return body, nil
}
