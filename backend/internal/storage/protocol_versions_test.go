package storage_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/brf-tech/filex/backend/internal/storage"
)

func TestProtocolVersionsIsOffUnlessTrue(t *testing.T) {
	for raw, want := range map[string]bool{
		``:                               false,
		`{}`:                             false,
		`{"root":"/x"}`:                  false,
		`{"protocol_versions":true}`:     true,
		`{"protocol_versions":false}`:    false,
		`{"protocol_versions":null}`:     false,
		`{"protocol_versions":"true"}`:   false,
		`{"protocol_versions":1}`:        false,
		`{"protocol_versions":true`:      false,
		`{"public_active_content":true}`: false,
	} {
		assert.Equal(t, want, storage.ProtocolVersionsIn([]byte(raw)), raw)
	}
}

func TestProtocolVersionsMustBeABoolean(t *testing.T) {
	assert.NoError(t, storage.ValidateProtocolVersions(map[string]any{}))
	assert.NoError(t, storage.ValidateProtocolVersions(map[string]any{"protocol_versions": true}))
	assert.NoError(t, storage.ValidateProtocolVersions(map[string]any{"protocol_versions": nil}))
	assert.Error(t, storage.ValidateProtocolVersions(map[string]any{"protocol_versions": "yes"}))
	assert.Error(t, storage.ValidateProtocolVersions(map[string]any{"protocol_versions": 1.0}))
}
