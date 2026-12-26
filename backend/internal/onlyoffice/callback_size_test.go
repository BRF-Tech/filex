package onlyoffice

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/model"
)

// A saved document has an upper size.
func TestCallback_ASavedDocumentHasAnUpperSize(t *testing.T) {
	was := maxSavedBytes
	t.Cleanup(func() { maxSavedBytes = was })
	maxSavedBytes = int64(len(docxBytes))

	h := newDocHarness(t, "rapor.docx", docxMime, "V1")
	ada := h.user(t, "ada@example.com", model.RoleUser)
	h.open(t, ada)
	save := func() (map[string]any, error) {
		p := dsCallback(h.sessionKey, StatusForceSave, h.ds.URL+"/saved", idStrings(ada)...)
		return h.postCallback(t, h.node.ID, p, headerToken(t, p))
	}
	h.serve(docxBytes)
	resp, err := save()
	assert.False(t, refusedCallback(resp, err), "one of the largest size is written: %v %v", resp, err)
	assert.Equal(t, docxBytes, h.disk(t))

	h.serve(docxBytes + "x")
	resp, err = save()
	assert.True(t, refusedCallback(resp, err), "%v %v", resp, err)
	assert.Equal(t, docxBytes, h.disk(t), "nothing of it is written")
}
