//go:build !windows

package plugins

import (
	"fmt"
	"os"
	"syscall"
)

func checkPrivate(path string, dir, created bool) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if dir {
		mode = 0700
	}
	stat, ok := st.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || st.IsDir() != dir || (!dir && (!st.Mode().IsRegular() || stat.Nlink != 1)) || st.Mode().Perm() != mode {
		return fmt.Errorf("unsafe private plugin storage")
	}
	return nil
}

// Older stores may be readable, but no other user may replace their children.
func checkStoreRoot(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || stat.Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0022 != 0 {
		return fmt.Errorf("unsafe plugin store")
	}
	return nil
}
