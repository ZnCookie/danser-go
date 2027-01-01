//go:build !windows

package settings

func isTransientRenameErr(error) bool {
	return false
}
