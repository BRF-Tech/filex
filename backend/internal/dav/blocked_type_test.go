package dav

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/model"
)

// A blocked file type is refused where the program is told: at the LOCK and
// at the empty PUT, 403 with the type. LOCK said 200 and the PUT after it 404,
// and a MOVE onto such a name put the document there in the trash before it
// was refused.
func TestABlockedFileTypeIsRefusedBeforeTheContent(t *testing.T) {
	d := newWinDrive(t)
	require.Equal(t, http.StatusCreated, d.do(http.MethodPut, "notes.txt", "notes", nil))
	d.rule(model.PermRuleSettings{BlockedExtensions: []string{"docx"}})
	for _, c := range []struct {
		method, rel, body string
		hdr               map[string]string
	}{
		{"LOCK", "report.docx", lockBody, nil},
		{"LOCK", "fresh.docx", lockBody, nil},
		{"PROPPATCH", "report.docx", timesBody, nil},
		{http.MethodPut, "fresh.docx", "", nil},
		{http.MethodPut, "report.docx", newReport, nil},
		{"MOVE", "notes.txt", "", map[string]string{"Destination": "/dav/depo/fresh.docx"}},
		{"MOVE", "notes.txt", "", map[string]string{"Destination": "/dav/depo/report.docx", "Overwrite": "T"}},
		{"COPY", "notes.txt", "", map[string]string{"Destination": "/dav/depo/report.docx", "Overwrite": "T"}},
	} {
		status, text := d.ask(c.method, c.rel, c.body, c.hdr)
		assert.Equal(t, http.StatusForbidden, status, "%s %s: %s", c.method, c.rel, text)
		assert.Contains(t, text, ".docx", "%s %s: the refusal names the type", c.method, c.rel)
	}
	d.unharmed("blocked type")
	assert.True(t, d.word(newReport))
	d.unharmed("Word")
	assert.Equal(t, http.StatusOK, d.do(http.MethodGet, "report.docx", "", nil))
	assert.Equal(t, http.StatusNoContent, d.do(http.MethodDelete, "report.docx", "", nil))
}
