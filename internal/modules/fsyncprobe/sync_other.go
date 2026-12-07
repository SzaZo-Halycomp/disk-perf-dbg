//go:build !linux

package fsyncprobe

import "os"

// fdatasync falls back to a full fsync where fdatasync does not exist.
func fdatasync(f *os.File) error { return f.Sync() }
