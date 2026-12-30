//go:build !windows

package sync

import "os"

// replaceFile moves src over dst.
func replaceFile(src, dst string) error { return os.Rename(src, dst) }
