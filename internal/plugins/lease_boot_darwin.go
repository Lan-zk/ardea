package plugins

import "syscall"

func bootID() string {
	id, _ := syscall.Sysctl("kern.bootsessionuuid")
	return id
}
