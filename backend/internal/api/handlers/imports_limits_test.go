package handlers_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/api/handlers"
)

func TestImport_HasAnEnd(t *testing.T) {
	t.Cleanup(handlers.SetImportMaxEntries(10))
	f := newImportFix(t)
	for i := range 9 {
		f.Cloud.Put(fmt.Sprintf("in/%d.txt", i), "x", importDay)
	}
	src := f.connect()
	job := f.begin(src, "", "alpha://d", "skip") // the folder and nine files
	assert.Equal(t, "ok", f.wait(job.ID).Status)

	f.Cloud.Put("in/one-more.txt", "x", importDay)
	got := f.wait(f.begin(src, "", "alpha://e", "skip").ID)
	assert.Equal(t, "failed", got.Status)
	assert.Equal(t, "import_too_many", got.ErrorCode)
	assert.Empty(t, f.here("e"), "nothing is begun that will not be finished")
}
