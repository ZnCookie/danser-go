//go:build !windows

package realm

import "os"

func openReadOnly(path string) (*os.File, error) {
	return os.Open(path)
}
