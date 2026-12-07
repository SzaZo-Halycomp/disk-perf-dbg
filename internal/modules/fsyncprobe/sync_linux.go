//go:build linux

package fsyncprobe

import (
	"os"
	"syscall"
)

// fdatasync flushes the file's data (not every metadata change), as a
// database commit does.
func fdatasync(f *os.File) error { return syscall.Fdatasync(int(f.Fd())) }
