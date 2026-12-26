// Package macfolders opens, in the Mac App Store copy's sync engine, the
// folders the person picked in the app.
//
// The engine is a child process in the app's sandbox. Apple documents that a
// child inherits the sandbox, and says that access granted to the parent while
// it runs is not part of that. Where macOS does not pass it on, the engine
// has to open the folders itself: the app hands over the bookmarks it keeps
// (desktop/src/mas-folders.ts) and this package gives them to the system.
//
// Only a binary built for it does so (build tag `mas`, with cgo, on macOS:
// desktop/scripts/fetch-cli.mjs --bookmarks). In every other one this is a
// variable that is taken out of the environment.
package macfolders

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
)

// Env carries the bookmarks: base64, separated by commas.
const Env = "FILEX_FOLDER_BOOKMARKS"

// OpenFromEnv opens every folder named in Env for as long as this process
// runs. A folder that does not open is said on w and left out: the others
// still sync, and its own pair reports what it could not read.
func OpenFromEnv(w io.Writer) {
	list := os.Getenv(Env)
	if list == "" {
		return
	}
	// Not for whatever this process starts.
	_ = os.Unsetenv(Env)
	openAll(list, openBookmark, w)
}

func openAll(list string, open func([]byte) error, w io.Writer) {
	for i, item := range strings.Split(list, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(item)
		if err == nil && len(data) == 0 {
			err = fmt.Errorf("empty")
		}
		if err == nil {
			err = open(data)
		}
		if err != nil {
			fmt.Fprintf(w, "filex: picked folder %d is not open to the sync engine: %v\n", i+1, err)
		}
	}
}
