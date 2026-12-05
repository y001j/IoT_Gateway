//go:build !linux

package video

import "os/exec"

// bindToParent 其他系统没有对应机制：网关被强制结束时需要手动清理 MediaMTX
func bindToParent(*exec.Cmd) {}
