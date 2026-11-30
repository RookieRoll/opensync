//go:build windows

package storage

import (
	"io/fs"
	"os"
)

// Windows directory entries omit usable device and inode identity, matching the
// frozen driver's zeroed fingerprint components.
func deviceInode(info fs.FileInfo) (uint64, uint64) { return 0, 0 }

func hardLinkCount(info fs.FileInfo) (uint64, bool) { return 0, false }

// copyFileStat preserves timestamps; Windows modes are not meaningful here.
func copyFileStat(handle *os.File, info fs.FileInfo) {
	modified := info.ModTime()
	_ = os.Chtimes(handle.Name(), modified, modified)
}
