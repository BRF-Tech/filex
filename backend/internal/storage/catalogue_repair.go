package storage

// catalogue_repair.go - what the scan does with a row it finds by its path
// whose parent is another folder (issue #383).
//
// The catalogue finds a row by its path; the file manager, the folder sizes
// and the path lookups find it by its parent. An older version left rows
// whose two disagree (a folder row deleted alone while its files stayed and
// the folder was catalogued again, files bound to a neighbouring folder, rows
// at the root with deeper paths), and such a row is on the storage but
// missing from its folder in the file manager. With `automatic` the scan puts
// it back under the folder its path is in - only its parent changes; with
// `warn` the scan leaves it and says how many it found, and Admin → Trash
// lists the deleted folders still holding items, with Put back and Move to
// trash.
//
// ONE default, here. A storage's own value (CatalogueRepairKey in its config
// map, the storage form's field, the same key over REST and the admin MCP
// tools) comes first; else the server's (sync.catalogue_repair in the config
// file, FILEX_CATALOGUE_REPAIR, set at start with SetCatalogueRepairDefault);
// else CatalogueRepairBuiltin.

import (
	"fmt"
	"strings"
	"sync/atomic"
)

const (
	// CatalogueRepairKey is the storage config key.
	CatalogueRepairKey = "catalogue_repair"
	// CatalogueRepairAutomatic: the scan puts such rows back.
	CatalogueRepairAutomatic = "automatic"
	// CatalogueRepairWarn: the scan leaves them and counts them.
	CatalogueRepairWarn = "warn"
	// CatalogueRepairBuiltin is the default when neither the storage nor the
	// server says.
	CatalogueRepairBuiltin = CatalogueRepairAutomatic
)

// catalogueRepairServer is the server's default; nil: CatalogueRepairBuiltin.
var catalogueRepairServer atomic.Pointer[string]

// normCatalogueRepair is v as a mode, or "" when it is none.
func normCatalogueRepair(v string) string {
	switch s := strings.ToLower(strings.TrimSpace(v)); s {
	case CatalogueRepairAutomatic, CatalogueRepairWarn:
		return s
	}
	return ""
}

// SetCatalogueRepairDefault sets the server's default (the config file's
// sync.catalogue_repair, FILEX_CATALOGUE_REPAIR). "" restores the built-in
// one. A value that is neither mode changes nothing and answers false: the
// caller says so once, at start.
func SetCatalogueRepairDefault(v string) bool {
	if strings.TrimSpace(v) == "" {
		catalogueRepairServer.Store(nil)
		return true
	}
	mode := normCatalogueRepair(v)
	if mode == "" {
		return false
	}
	catalogueRepairServer.Store(&mode)
	return true
}

// CatalogueRepairDefault is the mode of a storage that states none of its own.
func CatalogueRepairDefault() string {
	if p := catalogueRepairServer.Load(); p != nil {
		return *p
	}
	return CatalogueRepairBuiltin
}

// CatalogueRepairOf is the mode for a storage's config map: its own value
// when it is a mode, else CatalogueRepairDefault. A value that is no mode -
// one that got past ValidateScanConfig some other way - reads as the default.
func CatalogueRepairOf(cfg map[string]any) string {
	if v, ok := ConfigLookup(cfg, CatalogueRepairKey); ok {
		if s, isStr := v.(string); isStr {
			if mode := normCatalogueRepair(s); mode != "" {
				return mode
			}
		}
	}
	return CatalogueRepairDefault()
}

// ValidateScanConfig checks the scan settings in a storage's config map that
// have a fixed set of values (CatalogueRepairKey). Absent or empty is fine:
// the default applies. The admin API refuses a storage that fails; the scan
// exclusions are checked by internal/scanrule.
func ValidateScanConfig(cfg map[string]any) error {
	v, ok := ConfigLookup(cfg, CatalogueRepairKey)
	if !ok {
		return nil
	}
	if s, isStr := v.(string); isStr && normCatalogueRepair(s) != "" {
		return nil
	}
	return fmt.Errorf("%s must be one of %s, %s", CatalogueRepairKey, CatalogueRepairAutomatic, CatalogueRepairWarn)
}
