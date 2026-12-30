//go:build !windows

package regfile

import "os"

func openShared(name string) (Shared, error) {
	f, err := openChecked(name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	return f, nil
}
