//go:build !windows

package storage

import (
	"io/fs"
	"os"
	"syscall"
)

func deviceInode(info fs.FileInfo) (uint64, uint64) {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Dev), uint64(stat.Ino)
	}
	return 0, 0
}

func hardLinkCount(info fs.FileInfo) (uint64, bool) {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Nlink), true
	}
	return 0, false
}

// copyFileStat preserves the mode and timestamps of a native copy.
func copyFileStat(handle *os.File, info fs.FileInfo) {
	_ = handle.Chmod(info.Mode().Perm())
	modified := info.ModTime()
	_ = os.Chtimes(handle.Name(), modified, modified)
}
