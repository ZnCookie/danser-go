//go:build windows

package settings

// isTransientRenameErr reports whether an os.Rename error on Windows looks like
// a transient lock/sharing conflict from an external editor, cloud sync tool,
// or antivirus scanner holding the target file briefly open.
func isTransientRenameErr(err error) bool {
	return classifyRenameError(err)
}
