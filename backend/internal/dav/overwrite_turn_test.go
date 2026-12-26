package dav

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/writehook"
)

// A PUT over a file somebody else is writing on another surface waits for that
// write, and then keeps what it left. (Two PUTs never meet: the protocol's own
// lock refuses the second with a 423.)
func TestPut_WaitsForAnotherSurfacesWrite(t *testing.T) {
	ha, st := versionedHarness(t)
	ha.officePut(t, "doc.txt", "first")
	file := filepath.Join(ha.storageRoot(t, st), "doc.txt")

	done, err := writehook.Overwrite(context.Background(), st.ID, "doc.txt")
	require.NoError(t, err)
	defer done()
	answered := make(chan int, 1)
	go func() {
		resp := ha.req(t, http.MethodPut, "/dav/depo/doc.txt", ha.adminEmail, ha.adminPass, "third!", nil)
		answered <- resp.StatusCode
	}()
	select {
	case code := <-answered:
		t.Fatalf("the PUT did not wait: %d", code)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, os.WriteFile(file, []byte("second"), 0o644))
	done()
	assert.Equal(t, http.StatusCreated, <-answered)
	assert.Equal(t, []string{"first", "second"}, ha.versionBodies(t, st, "doc.txt"))
	assert.Equal(t, "third!", ha.officeGet(t, "doc.txt"))
}

// replace asks for a MOVE or a COPY of new.txt onto doc.txt.
func (ha *harness) replace(t *testing.T, method string) int {
	t.Helper()
	return ha.req(t, method, "/dav/depo/new.txt", ha.adminEmail, ha.adminPass, "",
		map[string]string{"Destination": ha.srv.URL + "/dav/depo/doc.txt", "Overwrite": "T"}).StatusCode
}

// The library trashes what is at the destination and then puts the new item
// there. One that cannot have its turn is told so before anything is trashed.
func TestReplace_OntoABusyFileIsA503AndChangesNothing(t *testing.T) {
	for _, method := range []string{"MOVE", "COPY"} {
		t.Run(method, func(t *testing.T) {
			old := writehook.TurnWait
			writehook.TurnWait = 50 * time.Millisecond
			t.Cleanup(func() { writehook.TurnWait = old })
			ha, st := versionedHarness(t)
			ha.officePut(t, "doc.txt", "the document")
			ha.officePut(t, "new.txt", "the new one")
			before := ha.nodeByPath(t, st.ID, "doc.txt")
			require.NotNil(t, before)

			done, err := writehook.Turn(context.Background(), st.ID, "doc.txt")
			require.NoError(t, err)
			defer done()
			assert.Equal(t, http.StatusServiceUnavailable, ha.replace(t, method))
			assert.Equal(t, "the document", ha.officeGet(t, "doc.txt"))
			assert.Equal(t, "the new one", ha.officeGet(t, "new.txt"))
			assert.Empty(t, trashedCopies(t, ha.storageRoot(t, st), "*"))
			if now := ha.nodeByPath(t, st.ID, "doc.txt"); assert.NotNil(t, now) {
				assert.Equal(t, before.ID, now.ID)
			}

			done()
			assert.Equal(t, http.StatusNoContent, ha.replace(t, method), "the turn is free again")
			assert.Equal(t, "the new one", ha.officeGet(t, "doc.txt"))
			free, err := writehook.Turn(context.Background(), st.ID, "doc.txt")
			require.NoError(t, err, "the request kept the turn")
			free()
		})
	}
}
