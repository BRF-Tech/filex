package storage_test

// Issue #383: what the scan does with a row it finds by its path whose parent
// is another folder - `automatic` (put it back) or `warn` (leave it, count
// it). One default, in internal/storage; the storage's own value beats the
// server's, and the server's beats the built-in one.
//
// ⚠ These tests set the server default, a process-wide value; each restores
// it, and none runs in parallel.

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/brf-tech/filex/backend/internal/storage"
)

func TestCatalogueRepair_OneDefaultTheStorageOverrides(t *testing.T) {
	t.Cleanup(func() { storage.SetCatalogueRepairDefault("") })
	auto, warn := storage.CatalogueRepairAutomatic, storage.CatalogueRepairWarn

	assert.Equal(t, auto, storage.CatalogueRepairBuiltin, "the built-in default repairs")
	assert.Equal(t, auto, storage.CatalogueRepairDefault())
	assert.Equal(t, auto, storage.CatalogueRepairOf(nil), "a storage that states nothing")
	assert.Equal(t, warn, storage.CatalogueRepairOf(map[string]any{storage.CatalogueRepairKey: "warn"}))
	assert.Equal(t, warn, storage.CatalogueRepairOf(map[string]any{storage.CatalogueRepairKey: " WARN "}), "spelled loosely, still the mode")
	assert.Equal(t, auto, storage.CatalogueRepairOf(map[string]any{storage.CatalogueRepairKey: ""}), "empty is unset")
	assert.Equal(t, auto, storage.CatalogueRepairOf(map[string]any{storage.CatalogueRepairKey: "sometimes"}),
		"a value that is no mode reads as the default, never as warn")

	require.True(t, storage.SetCatalogueRepairDefault("warn"))
	assert.Equal(t, warn, storage.CatalogueRepairOf(nil), "the server's default reaches a storage that states nothing")
	assert.Equal(t, auto, storage.CatalogueRepairOf(map[string]any{storage.CatalogueRepairKey: "automatic"}),
		"the storage's own value beats the server's")

	assert.False(t, storage.SetCatalogueRepairDefault("never"), "a value that is neither mode is refused")
	assert.Equal(t, warn, storage.CatalogueRepairDefault(), "…and changes nothing")

	require.True(t, storage.SetCatalogueRepairDefault(""))
	assert.Equal(t, auto, storage.CatalogueRepairDefault(), "empty restores the built-in default")
}

func TestCatalogueRepair_TheAPIRefusesAValueThatIsNoMode(t *testing.T) {
	for _, ok := range []map[string]any{
		nil,
		{},
		{storage.CatalogueRepairKey: ""},
		{storage.CatalogueRepairKey: "automatic"},
		{storage.CatalogueRepairKey: "warn"},
		{"scan_exclude": "*.tmp"},
	} {
		assert.NoError(t, storage.ValidateScanConfig(ok), "%v", ok)
	}
	for _, bad := range []map[string]any{
		{storage.CatalogueRepairKey: "sometimes"},
		{storage.CatalogueRepairKey: true},
		{storage.CatalogueRepairKey: 1.0},
	} {
		err := storage.ValidateScanConfig(bad)
		require.Error(t, err, "%v", bad)
		assert.Contains(t, err.Error(), "catalogue_repair must be one of automatic, warn")
	}
}

// The storage form draws the setting from the descriptor's scan fields, with
// the other scan settings: both modes, labelled through the catalogue, and the
// default shown is the server's - a form never offers what the storage would
// not get.
func TestCatalogueRepair_TheFormFieldOffersBothModesAndTheServersDefault(t *testing.T) {
	t.Cleanup(func() { storage.SetCatalogueRepairDefault("") })
	find := func() storage.Field {
		for _, f := range storage.ScanFields() {
			if f.Key == storage.CatalogueRepairKey {
				return f
			}
		}
		t.Fatal("no catalogue_repair among the scan fields")
		return storage.Field{}
	}

	f := find()
	assert.Equal(t, storage.FieldSelect, f.Type)
	assert.True(t, f.Advanced, "a rarely needed knob is under Advanced")
	assert.Equal(t, "storages.fields.catalogueRepair", f.I18nKey)
	assert.Equal(t, "storages.fieldHelp.catalogueRepair", f.HelpI18nKey)
	assert.Contains(t, f.Help, "never its name, path, shares, versions or access", "the help says what does not change")
	vals := []string{}
	for _, o := range f.Options {
		vals = append(vals, o.Value)
		assert.NotEmpty(t, o.I18nKey, o.Value)
	}
	assert.Equal(t, []string{storage.CatalogueRepairAutomatic, storage.CatalogueRepairWarn}, vals)
	assert.Equal(t, storage.CatalogueRepairAutomatic, f.Default)

	require.True(t, storage.SetCatalogueRepairDefault("warn"))
	assert.Equal(t, storage.CatalogueRepairWarn, find().Default, "the form shows the server's default")
}
