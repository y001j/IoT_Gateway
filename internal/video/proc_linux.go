//go:build linux

package video

import (
	"os/exec"
	"syscall"
)

// bindToParent 网关异常退出（含 SIGKILL）时让内核结束子进程，避免残留进程继续推流。
// Pdeathsig 绑定的是创建子进程的线程，调用方需要 runtime.LockOSThread。
func bindToParent(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
