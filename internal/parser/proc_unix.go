//go:build unix

package parser

import (
	"os/exec"
	"syscall"
)

type processTree int

func startTree(cmd *exec.Cmd) (processTree, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	return processTree(cmd.Process.Pid), nil
}
func (t processTree) terminate() { _ = syscall.Kill(-int(t), syscall.SIGTERM) }
func (t processTree) kill()      { _ = syscall.Kill(-int(t), syscall.SIGKILL) }
