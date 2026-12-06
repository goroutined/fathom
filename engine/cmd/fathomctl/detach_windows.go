//go:build windows

package main

import (
	"errors"
	"os/exec"
	"strconv"
)

// detach Windows 上暂时不做：让子进程脱离调用方要用另一套机制，还没验证过。
func detach(cmd *exec.Cmd) error {
	return errors.New("后台启动暂时不支持 Windows：请在一个终端里运行 fathomctl serve，再打开它打印的地址")
}

// killProcess 请求一个进程退出。pid 来自服务自己的报告，不是按端口猜的。
func killProcess(pid int) error {
	return exec.Command("taskkill", "/PID", strconv.Itoa(pid)).Run()
}
