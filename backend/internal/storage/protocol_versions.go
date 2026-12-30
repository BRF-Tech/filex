package storage

// Versions of files overwritten over SFTP, FTPS and NFS (GitHub #213).
//
// Every other surface keeps the content a write replaces. These three never
// did: a sync tool or a camera writes the same file hundreds of times a day
// over them, and each version is a whole copy. The storage's administrator
// decides: the switch is in the storage's config map beside the scan settings,
// and like them it is the storage's, not the driver's - Init never reads it.
//
// ⚠ Absent is off. A storage from before the switch goes on as it did, without
// a migration and without its disk filling up after an update.

import (
	"encoding/json"
	"fmt"
)

// ProtocolVersionsKey is the config key of the switch.
const ProtocolVersionsKey = "protocol_versions"

// ProtocolVersionsIn reports whether a storage's config turns the switch on:
// only the JSON value true does.
func ProtocolVersionsIn(raw []byte) bool { return switchIn(raw, ProtocolVersionsKey) }

// ValidateProtocolVersions refuses a value of the switch other than true or
// false, before it is stored: "yes" or 1 would read as off.
func ValidateProtocolVersions(cfg map[string]any) error {
	v, ok := cfg[ProtocolVersionsKey]
	if !ok || v == nil {
		return nil
	}
	if _, isBool := v.(bool); !isBool {
		return fmt.Errorf("%s must be true or false", ProtocolVersionsKey)
	}
	return nil
}

// switchIn reports whether raw, a storage's config, has key with the JSON
// value true. Anything else, a config that does not parse too, is off.
func switchIn(raw []byte, key string) bool {
	if len(raw) == 0 {
		return false
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return false
	}
	var on bool
	return json.Unmarshal(cfg[key], &on) == nil && on
}
