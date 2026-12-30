package winserver

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/brf-tech/filex/backend/internal/leafname"
	"github.com/brf-tech/filex/backend/internal/storage"
)

// oneNamed are the verbs whose second string is no path.
var oneNamed = map[string]bool{
	"WriteWithMime": true, "PresignDownloadAs": true, "UploadPart": true, "CompleteMultipart": true, "AbortMultipart": true,
}

// EveryVerbRefuses calls each method of drv that takes a path with bad in the
// place of each path, and wants the refusal of a name before any server is
// asked: drv has none. A verb written later is in it by itself.
func EveryVerbRefuses(t *testing.T, name string, drv storage.Driver, bad string) {
	t.Helper()
	ctxType, errType := reflect.TypeOf((*context.Context)(nil)).Elem(), reflect.TypeOf((*error)(nil)).Elem()
	v, verbs := reflect.ValueOf(drv), 0
	for i := 0; i < v.NumMethod(); i++ {
		m, mt := v.Type().Method(i).Name, v.Method(i).Type()
		if mt.NumIn() < 2 || mt.In(0) != ctxType || mt.In(1).Kind() != reflect.String || mt.NumOut() == 0 || mt.Out(mt.NumOut()-1) != errType {
			continue
		}
		if m == "Space" && (name == "webdav" || name == "smb") {
			continue // asks about the whole storage, whatever the path
		}
		verbs++
		paths := 1
		if !oneNamed[m] && mt.NumIn() > 2 && mt.In(2).Kind() == reflect.String {
			paths = 2
		}
		for at := 1; at <= paths; at++ {
			t.Run(fmt.Sprintf("%s/%s/%d", name, m, at), func(t *testing.T) {
				defer func() {
					if r := recover(); r != nil {
						t.Fatalf("went on to the server: %v", r)
					}
				}()
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				in := []reflect.Value{reflect.ValueOf(ctx)}
				for k := 1; k < mt.NumIn(); k++ {
					in = append(in, reflect.Zero(mt.In(k)))
				}
				for k := 1; k <= paths; k++ {
					in[k] = reflect.ValueOf("alice/x")
				}
				in[at] = reflect.ValueOf(bad)
				out := v.Method(i).Call(in)
				if err, _ := out[len(out)-1].Interface().(error); !errors.Is(err, leafname.ErrRefused) {
					t.Fatalf("answered %v", err)
				}
			})
		}
	}
	if verbs < 9 {
		t.Errorf("%s: only %d verbs were found", name, verbs)
	}
}
