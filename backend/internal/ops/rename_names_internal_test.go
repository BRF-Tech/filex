package ops

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/apierr"
)

func TestNamesNow(t *testing.T) {
	var left []renameLeft
	for i := range skipsShown + 2 {
		left = append(left, renameLeft{was: fmt.Sprintf("x/%d", i), is: fmt.Sprintf("x/%d (2)", i)})
	}
	code, params := namesNow("rename_left", left[:2])
	assert.Equal(t, "rename_left_names", code)
	assert.Contains(t, apierr.Text("en", code, params), "Old name → name now: “0” → “0 (2)”, “1” → “1 (2)”.")
	for base, lang := range map[string]string{"rename_left": "en", "rename_half_left": "tr"} {
		code, params = namesNow(base, left)
		said := apierr.Text(lang, code, params)
		assert.Contains(t, said, "“4” → “4 (2)”")
		assert.NotContains(t, said, "“5”")
		assert.Contains(t, said, map[string]string{"en": "and 2 more.", "tr": "ve 2 tane daha."}[lang])
	}
	code, _ = namesNow("rename_half_left", nil)
	assert.Equal(t, "rename_half_left", code)
}
