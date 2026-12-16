//go:build !windows

package platform

import (
	"os"
	"syscall"
)

func init() {
	checkDirOwnerUID = func(info os.FileInfo) bool {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return false
		}
		return st.Uid == uint32(os.Getuid())
	}
}
