//go:build windows

package nfs

import "os"

func fileInode(_ os.FileInfo) uint64 {
	return 0
}
