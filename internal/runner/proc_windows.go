//go:build windows

package runner

import "os/exec"

// setProcessGroup 在 Windows 上为空操作（不支持 POSIX Setpgid 进程组）。
func setProcessGroup(_ *exec.Cmd) {}

func processGroupID(_ *exec.Cmd) int {
	return 0
}

// killByPGID 在 Windows 上退化为直接终止主 ssh/scp 子进程。
func killByPGID(_ int, cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
