package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/srvtext"
)

func TestImport_EveryReasonHasItsSentence(t *testing.T) {
	for _, reason := range importReasons {
		for _, lang := range []string{"en", "tr"} {
			key := "server.import.reason." + reason
			assert.NotEmpty(t, srvtext.Text(lang, key, nil), lang)
			assert.NotEqual(t, key, srvtext.Text(lang, key, nil), lang)
			assert.NotContains(t, importReasonText(lang, reason, "d/file.part"), "{", lang)
		}
	}
}
