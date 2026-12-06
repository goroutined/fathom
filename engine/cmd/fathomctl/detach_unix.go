//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detach 让子进程进入一个新的会话，不再挂在启动它的那条命令的进程组里。
// 宿主清理「这条命令名下的整组进程」时，就不会把服务一起带走。
func detach(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

// killProcess 请求一个进程退出。pid 来自服务自己的报告，不是按端口猜的。
func killProcess(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}
