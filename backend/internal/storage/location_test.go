package storage_test

import (
	"encoding/json"
	"testing"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// What moves a storage and what does not (location.go). `kept` is the key and
// value the answer must carry where the caller's spelling differs.
//
// Break: let KeepLocation keep the caller's config - the "kept" cases fail.
// Break: treat an undeclared key as free - "an unknown key", "no descriptor".
func TestKeepLocation(t *testing.T) {
	storage.RegisterDescriptor(storage.Descriptor{Driver: "location-test", Fields: []storage.Field{
		{Key: "team", Type: storage.FieldString},                                     // says nothing about itself
		{Key: "color", Type: storage.FieldString, TenantEditable: true},              // free
		{Key: "folder", Type: storage.FieldString, Root: true, TenantEditable: true}, // marked by mistake
		{Key: "api_url", Type: storage.FieldString, TenantEditable: true},            // marked by mistake
	}})
	t.Cleanup(func() { storage.UnregisterDescriptor("location-test") })

	const sftp = `{"host":"nas","port":22,"user":"bob","password":"pw","base_path":"/srv/acme"}`
	const s3 = `{"bucket":"b","prefix":"acme/","endpoint":"https://s3.example.com","access_key":"AK","secret_key":"SK","path_style":true}`
	for _, c := range []struct {
		name, driver, prev, next, moved string
		kept                            map[string]any
	}{
		{name: "unchanged", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a"}`},
		{name: "another path", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/b"}`, moved: "path"},
		{name: "its parent", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a/.."}`, moved: "path"},
		{name: "through the alias", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"root":"/srv/b"}`, moved: "path"},
		{name: "the alias for the key", driver: "local", prev: `{"root":"/srv/a"}`, next: `{"path":"/srv/a"}`, kept: map[string]any{"root": "/srv/a", "path": nil}},
		{name: "an alias planted beside the key", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a","root":"/srv/b"}`, kept: map[string]any{"root": nil}},
		{name: "a blank key over the alias", driver: "local", prev: `{"root":"/srv/a"}`, next: `{"path":" ","root":"/srv/a"}`, kept: map[string]any{"path": nil}},
		{name: "path dropped", driver: "local", prev: `{"path":"/srv/a"}`, next: `{}`, moved: "path"},
		{name: "null config", driver: "local", prev: `{"path":"/srv/a"}`, next: `null`, moved: "path"},
		{name: "not an object", driver: "local", prev: `{"path":"/srv/a"}`, next: `[1]`, moved: "config"},
		{name: "a trailing slash", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a/"}`, kept: map[string]any{"path": "/srv/a"}},
		{name: "a raw prefix without its slash", driver: "s3", prev: s3, next: `{"bucket":"b","prefix":"acme","endpoint":"https://s3.example.com/","access_key":"***","secret_key":"***","path_style":true}`, kept: map[string]any{"prefix": "acme/", "access_key": "AK"}},
		{name: "links followed", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a","follow_symlinks":true}`, moved: "follow_symlinks"},
		{name: "links written out as off", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a","follow_symlinks":false}`},
		{name: "scan settings", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a","scan_exclude":".*","lazy_fill":"on_open"}`, kept: map[string]any{"scan_exclude": ".*"}},
		{name: "scan setting removed", driver: "local", prev: `{"path":"/srv/a","scan_exclude":".*"}`, next: `{"path":"/srv/a"}`, kept: map[string]any{"scan_exclude": nil}},
		{name: "an unknown key", driver: "local", prev: `{"path":"/srv/a"}`, next: `{"path":"/srv/a","Path":"/srv/b"}`, moved: "Path"},

		{name: "sftp as shown, the port as text", driver: "sftp", prev: sftp, next: `{"host":"nas","port":"22","user":"bob","password":"***","base_path":"/srv/acme/"}`},
		{name: "sftp default port left out", driver: "sftp", prev: sftp, next: `{"host":"nas","user":"bob","password":"***","root":"/srv/acme"}`, kept: map[string]any{"port": float64(22)}},
		{name: "sftp another port", driver: "sftp", prev: sftp, next: `{"host":"nas","port":2222,"user":"bob","password":"***","base_path":"/srv/acme"}`, moved: "port"},
		{name: "sftp another user", driver: "sftp", prev: sftp, next: `{"host":"nas","port":22,"username":"eve","password":"x","base_path":"/srv/acme"}`, moved: "user"},
		{name: "sftp a key file of the server", driver: "sftp", prev: sftp, next: `{"host":"nas","port":22,"user":"bob","key_path":"/data/id","base_path":"/srv/acme"}`, moved: "key_path"},
		{name: "sftp host check off", driver: "sftp", prev: sftp, next: `{"host":"nas","port":22,"user":"bob","insecure_skip_host_key":true,"base_path":"/srv/acme"}`, moved: "insecure_skip_host_key"},
		{name: "sftp a rotated password", driver: "sftp", prev: sftp, next: `{"host":"nas","port":22,"user":"bob","password":"new","base_path":"/srv/acme"}`, kept: map[string]any{"password": "new"}},

		{name: "s3 another bucket", driver: "s3", prev: s3, next: `{"bucket":"c","prefix":"acme/","endpoint":"https://s3.example.com","access_key":"***","secret_key":"***","path_style":true}`, moved: "bucket"},
		{name: "s3 another endpoint", driver: "s3", prev: s3, next: `{"bucket":"b","prefix":"acme/","endpoint":"http://10.0.0.1","access_key":"***","secret_key":"***","path_style":true}`, moved: "endpoint"},

		{name: "a field that says nothing", driver: "location-test", prev: `{"team":"a"}`, next: `{"team":"b"}`, moved: "team"},
		{name: "a field that says it is free", driver: "location-test", prev: `{"color":"a"}`, next: `{"color":"b"}`, kept: map[string]any{"color": "b"}},
		{name: "a root cannot be free", driver: "location-test", prev: `{"folder":"a"}`, next: `{"folder":"b"}`, moved: "folder"},
		{name: "an address cannot be free", driver: "location-test", prev: `{"api_url":"a"}`, next: `{"api_url":"b"}`, moved: "api_url"},
		{name: "no descriptor", driver: "plugin:stopped", prev: `{"space":"a"}`, next: `{"space":"b"}`, moved: "space"},
		{name: "no descriptor, unchanged", driver: "plugin:stopped", prev: `{"space":"a","token":"t"}`, next: `{"space":"a","token":"***"}`, kept: map[string]any{"token": "t"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw, moved := storage.KeepLocation(c.driver, json.RawMessage(c.next), c.driver, json.RawMessage(c.prev))
			if moved != c.moved {
				t.Fatalf("moved = %q, want %q", moved, c.moved)
			}
			if moved != "" {
				return
			}
			got := map[string]any{}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			for k, want := range c.kept {
				if got[k] != want {
					t.Errorf("%s = %v, want %v (kept %s)", k, got[k], want, raw)
				}
			}
		})
	}

	if _, moved := storage.KeepLocation("sftp", json.RawMessage(`{"path":"/a"}`), "local", json.RawMessage(`{"path":"/a"}`)); moved != "driver" {
		t.Errorf("another driver: moved = %q", moved)
	}
}

// Every setting of the built-in drivers a tenant's administrator may change,
// named: a new mark is a decision, taken here.
func TestTenantEditableFields(t *testing.T) {
	free := map[string]bool{
		"password": true, "private_key": true, "secret_key": true, "disable_presign": true,
		"attempt_timeout_s": true, "max_attempts": true, "total_timeout_s": true,
	}
	for _, name := range []string{"ftp", "local", "s3", "sftp", "smb", "webdav"} {
		d, ok := storage.DescriptorFor(name)
		if !ok {
			t.Fatalf("no descriptor for %s", name)
		}
		for _, f := range d.Fields {
			if f.TenantEditable != free[f.Key] {
				t.Errorf("%s.%s: tenant_editable = %v", name, f.Key, f.TenantEditable)
			}
		}
	}
}
