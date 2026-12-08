//go:build !windows

package runner

import (
	"os/exec"
	"syscall"
)

// setProcessGroup 让 ssh/scp 子进程成为新进程组组长，便于超时后整组清理。
func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func processGroupID(cmd *exec.Cmd) int {
	if cmd.Process == nil {
		return 0
	}
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		return 0
	}
	return pgid
}

// killByPGID 在 context 超时后 best-effort 杀掉整棵子进程树。
// 仅杀本次 cmd 的 pgid，不 SIGKILL 其他 ssh ControlMaster。
// 共享 control socket（cm-%C 按 host 哈希）不在此删除，靠 ControlPersist 空闲回收。
func killByPGID(pgid int, cmd *exec.Cmd) {
	if pgid > 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		return
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
