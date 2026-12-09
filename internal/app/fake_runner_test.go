package app

import (
	"context"
	"fmt"
	"testing"

	"github.com/CodingOX/ssh-remote/internal/runner"
)

// fakeRunner 内存测试适配器：实现 app.Runner 接缝，按用例独立构造，支持 t.Parallel()。
type fakeRunner struct {
	t          *testing.T
	sshExec    func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error)
	scpGet     func(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error)
	scpPut     func(ctx context.Context, opt runner.Options, host, localPath, remotePath string) (*runner.ExecResult, error)
	envStatus  func(opt runner.Options) runner.EnvStatus
	defaultEnv *runner.EnvStatus
}

func (f *fakeRunner) SSHExec(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
	if f.sshExec != nil {
		return f.sshExec(ctx, opt, host, command)
	}
	if f.t != nil {
		f.t.Helper()
		f.t.Fatalf("unexpected SSHExec(host=%q, cmd=%q)", host, command)
	}
	return nil, fmt.Errorf("unexpected SSHExec(%q, %q)", host, command)
}

func (f *fakeRunner) SCPGet(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error) {
	if f.scpGet != nil {
		return f.scpGet(ctx, opt, host, remotePath, localPath)
	}
	if f.t != nil {
		f.t.Helper()
		f.t.Fatalf("unexpected SCPGet(host=%q, remote=%q, local=%q)", host, remotePath, localPath)
	}
	return nil, fmt.Errorf("unexpected SCPGet(%q, %q, %q)", host, remotePath, localPath)
}

func (f *fakeRunner) SCPPut(ctx context.Context, opt runner.Options, host, localPath, remotePath string) (*runner.ExecResult, error) {
	if f.scpPut != nil {
		return f.scpPut(ctx, opt, host, localPath, remotePath)
	}
	if f.t != nil {
		f.t.Helper()
		f.t.Fatalf("unexpected SCPPut(host=%q, local=%q, remote=%q)", host, localPath, remotePath)
	}
	return nil, fmt.Errorf("unexpected SCPPut(%q, %q, %q)", host, localPath, remotePath)
}

func (f *fakeRunner) EnvStatus(opt runner.Options) runner.EnvStatus {
	if f.envStatus != nil {
		return f.envStatus(opt)
	}
	if f.defaultEnv != nil {
		return *f.defaultEnv
	}
	return runner.EnvStatus{
		SSHBinary:  true,
		SCPBinary:  true,
		MuxEnabled: true,
	}
}
