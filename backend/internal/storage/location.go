package storage

// Where a storage points, and who may move it (GHSA-fq96-c5q8-9p75).
//
// On a multi-tenant install a tenant's administrator edits the storages linked
// to their tenant: the name, the access rules, the scan settings, a rotated
// password. WHERE such a storage points - its path, host, bucket, prefix, the
// driver itself - is what keeps one tenant's files apart from another's and
// from filex's own, so it is the platform operator's.
//
// ⚠⚠ The rule names what is FREE, never what is protected. A field a tenant's
// administrator may change says so in its descriptor (Field.TenantEditable) or
// is one of the storage's own settings (storageKeys); every other key - a
// driver's new field, one a storage plugin declared, one nobody declared -
// counts as part of the location. A forgotten mark refuses a harmless change;
// a forgotten entry in a list of forbidden keys would open a tenant.

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
)

// storageKeys are the config keys that belong to the storage rather than to
// its driver: Init reads none of them, so none can say where it points.
func storageKeys() map[string]bool {
	keys := map[string]bool{PublicActiveContentKey: true, ProtocolVersionsKey: true}
	for _, f := range append(ScanFields(), LazyFields()...) {
		keys[f.Key] = true
	}
	return keys
}

// KeepLocation holds a saved storage to the place it points at. It compares
// next (on driver) with what is saved (prev on prevDriver) and answers:
//
//   - moved: the name of the first setting that would move it ("driver", or a
//     config key), "" when nothing would. A form sent back as it was shown
//     moves nothing: masked credentials, an older spelling of a key, a
//     trailing slash, 22 for "22" and a default written out are the same.
//   - the configuration to save when nothing moved: next, with every key of
//     the location exactly as it is SAVED. Two spellings judged the same here
//     may not be the same to a driver ("team" and "team/" as a raw prefix), so
//     the caller's spelling is never the one stored or opened.
func KeepLocation(driver string, next json.RawMessage, prevDriver string, prev json.RawMessage) (kept json.RawMessage, moved string) {
	if driver != prevDriver {
		return nil, "driver"
	}
	cfg, ok := configMap(next)
	if !ok {
		return nil, "config"
	}
	old, ok := configMap(prev)
	if !ok {
		return nil, "config"
	}

	fieldOf := map[string]Field{}
	desc, _ := DescriptorFor(driver) // none: every key is an undeclared one
	for _, f := range desc.Fields {
		for _, k := range append([]string{f.Key}, f.Aliases...) {
			fieldOf[k] = f
		}
		if f.TenantEditable {
			continue
		}
		a, _ := ConfigLookup(cfg, f.Key, f.Aliases...)
		b, _ := ConfigLookup(old, f.Key, f.Aliases...)
		if !samePlace(driver, f, a, b) {
			return nil, f.Key
		}
	}

	own := storageKeys()
	free := func(key string) bool {
		if f, declared := fieldOf[key]; declared {
			return f.TenantEditable
		}
		return own[key]
	}
	for _, k := range undeclaredKeys(fieldOf, cfg, old) {
		if !free(k) && !samePlace(driver, Field{Key: k}, cfg[k], old[k]) {
			return nil, k
		}
	}

	out := map[string]any{}
	for k, v := range cfg {
		if free(k) {
			out[k] = v
		}
	}
	for k, v := range old {
		if !free(k) {
			out[k] = v
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, "config"
	}
	return raw, ""
}

// configMap decodes a configuration; none, or null, is an empty one. ok is
// false for anything that is not a JSON object.
func configMap(raw json.RawMessage) (map[string]any, bool) {
	cfg := map[string]any{}
	if len(raw) == 0 {
		return cfg, true
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, false
	}
	return cfg, true
}

func undeclaredKeys(declared map[string]Field, cfgs ...map[string]any) []string {
	seen := map[string]bool{}
	var out []string
	for _, cfg := range cfgs {
		for k := range cfg {
			if _, is := declared[k]; is || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// samePlace reports whether next says the same as prev for one setting of the
// location.
func samePlace(driver string, f Field, next, prev any) bool {
	if isMasked(next) && IsSecretField(driver, f.Key) {
		return true // "keep the one I was shown"
	}
	return reflect.DeepEqual(placeValue(f, next), placeValue(f, prev))
}

// placeValue is a setting's value in the one form samePlace compares: nil for
// one that is not set, or set to what the driver does without it.
func placeValue(f Field, v any) any {
	if isEmptyValue(v) {
		if f.Default == nil {
			return nil
		}
		v = f.Default
	}
	switch {
	case f.Type == FieldInt:
		if n, ok := lazyInt(v); ok {
			return n
		}
	case f.Type == FieldBool:
		if v == false && f.Default == nil {
			return nil
		}
	case f.Root || isAddressKey(strings.ToLower(f.Key)):
		if s, ok := v.(string); ok {
			// "/" alone stays a value of its own, never "not set".
			if t := strings.TrimRight(s, `/\`); t != "" {
				return t
			}
		}
	}
	return v
}

// placesStorage reports whether a field cannot be marked TenantEditable
// whatever its driver says: the root, and an address.
func placesStorage(f Field) bool {
	if f.Root {
		return true
	}
	for _, k := range append([]string{f.Key}, f.Aliases...) {
		if isAddressKey(strings.ToLower(k)) {
			return true
		}
	}
	return false
}
