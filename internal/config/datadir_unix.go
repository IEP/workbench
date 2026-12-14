//go:build unix

package config

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// checkOwner refuses a data directory that another user owns or that others may write.
func checkOwner(dir string, info fs.FileInfo) error {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("data directory %s belongs to another user (uid %d); use your own (data_dir, or serve --home)", dir, st.Uid)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("data directory %s can be written by other users (mode %v); run chmod go-w on it", dir, info.Mode().Perm())
	}
	return nil
}
