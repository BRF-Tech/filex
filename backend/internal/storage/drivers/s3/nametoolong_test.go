package s3

// A store that refuses an object for the length of its key (KeyTooLongError)
// must read as storage.ErrNameTooLong, the answer every door has words for.
//
// Break: drop the nameRefusal call from policy.operation (resilience.go) and
// the first test fails - the error is the SDK's own.

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// keyLimitedStore answers every upload with one refusal, and counts them.
type keyLimitedStore struct {
	status int
	code   string
	puts   atomic.Int32
}

func (s *keyLimitedStore) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
	}
	s.puts.Add(1)
	return storeAnswer(r, s.status, `<Error><Code>`+s.code+`</Code><Message>refused</Message></Error>`), nil
}

func TestWrite_StoreKeyRefusalIsNameTooLong(t *testing.T) {
	store := &keyLimitedStore{status: http.StatusBadRequest, code: "KeyTooLongError"}
	d := sizeLimitedDriver(t, store)

	err := d.Write(context.Background(), strings.Repeat("n", 1100)+".txt", bytes.NewReader([]byte("x")), 1)
	require.Error(t, err)
	assert.True(t, storage.IsNameTooLong(err), "the store's KeyTooLongError must read as storage.ErrNameTooLong: %v", err)
	assert.Contains(t, err.Error(), "KeyTooLongError", "the store's own words stay in the error, for the log")
	assert.Equal(t, int32(1), store.puts.Load(), "a name the store refuses is not sent again")
}

// Another refusal with the same status is not about the name.
func TestWrite_OtherRefusalIsNotNameTooLong(t *testing.T) {
	d := sizeLimitedDriver(t, &keyLimitedStore{status: http.StatusBadRequest, code: "InvalidArgument"})

	err := d.Write(context.Background(), "a.txt", bytes.NewReader([]byte("x")), 1)
	require.Error(t, err)
	assert.False(t, storage.IsNameTooLong(err), "InvalidArgument is not a name limit: %v", err)
}
