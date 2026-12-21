//go:build !darwin && !windows

package plugins

import (
	"os"
	"runtime"
	"strings"
)

func bootID() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
