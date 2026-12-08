//go:build !windows

package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestRunCapturedKillsProcessGroupOnTimeout 验证命令超时时整棵 ssh 进程树被清理（Setpgid + 杀进程组）。
func TestRunCapturedKillsProcessGroupOnTimeout(t *testing.T) {
	dir := t.TempDir()
	childPIDFile := filepath.Join(dir, "child.pid")
	fakeSSH := filepath.Join(dir, "ssh")
	mainGo := filepath.Join(dir, "main.go")
	const fakeSSHMain = `package main

import (
	"os"
	"os/exec"
	"strconv"
)

func main() {
	pidFile := os.Getenv("RUNNER_TEST_CHILD_PIDFILE")
	child := exec.Command("sleep", "600")
	if err := child.Start(); err != nil {
		os.Exit(1)
	}
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o644)
	_ = child.Wait()
}
`
	if err := os.WriteFile(mainGo, []byte(fakeSSHMain), 0o644); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", fakeSSH, mainGo)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fake ssh: %v\n%s", err, out)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RUNNER_TEST_CHILD_PIDFILE", childPIDFile)

	type runOutcome struct {
		res *ExecResult
		err error
	}
	done := make(chan runOutcome, 1)
	go func() {
		res, err := runCaptured(context.Background(), Options{Timeout: 2 * time.Second}, "ssh", []string{"host"})
		done <- runOutcome{res: res, err: err}
	}()

	// 先等到 fake ssh 写出子进程 PID，避免超时杀进程与写文件竞态。
	const pidPollInterval = 50 * time.Millisecond
	const pidPollMax = 5 * time.Second
	var (
		raw    []byte
		pidErr error
	)
	pidDeadline := time.Now().Add(pidPollMax)
	for time.Now().Before(pidDeadline) {
		raw, pidErr = os.ReadFile(childPIDFile)
		if pidErr == nil {
			break
		}
		time.Sleep(pidPollInterval)
	}

	outcome := <-done
	if outcome.err != nil {
		t.Fatalf("runCaptured: %v", outcome.err)
	}

	if pidErr != nil {
		sshPath, lookErr := exec.LookPath("ssh")
		t.Fatalf(
			"child pid file never appeared within %s: %v\nPATH=%q\nLookPath(ssh)=%q lookErr=%v\nfakeSSH=%q %s\nrunCaptured: TimedOut=%v ExitCode=%d stderr=%q",
			pidPollMax, pidErr,
			os.Getenv("PATH"),
			sshPath, lookErr,
			fakeSSH, fileExecSummary(fakeSSH),
			outcome.res.TimedOut, outcome.res.ExitCode, outcome.res.Stderr,
		)
	}

	if !outcome.res.TimedOut {
		t.Fatalf("expected TimedOut, got ExitCode=%d stderr=%q", outcome.res.ExitCode, outcome.res.Stderr)
	}

	childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse child pid %q: %v", raw, err)
	}
	if processRunning(childPID) {
		t.Fatalf("child process %d still running after timeout kill", childPID)
	}
}

func fileExecSummary(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Sprintf("stat err=%v", err)
	}
	return fmt.Sprintf("mode=%s size=%d executable=%v", info.Mode(), info.Size(), info.Mode()&0o111 != 0)
}

// processRunning 判断进程是否仍可被调度运行。
// 在 Linux 容器中，已被 SIGKILL 的孤儿子进程可能短暂保留为僵尸态；
// 这时 kill(pid, 0) 仍会成功，但进程已不能继续执行，不能判为清理失败。
func processRunning(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil || proc.Signal(syscall.Signal(0)) != nil {
		return false
	}

	state, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	return !strings.HasPrefix(strings.TrimSpace(string(state)), "Z")
}
