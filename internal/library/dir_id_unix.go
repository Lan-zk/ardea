//go:build !windows

package library

import (
	"fmt"
	"os"
	"syscall"
)

func directoryID(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", path)
	}
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("unix:%d:%d", st.Dev, st.Ino), nil
}
