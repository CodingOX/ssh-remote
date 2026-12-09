package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/runner"
)

// read_only=true 时 Put 在策略层即拒，不得发起 scp。
func TestPutDeniesWhenReadOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	local := filepath.Join(dir, "x.txt")
	if err := os.WriteFile(local, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}

	p := policy.Default()
	p.ReadOnly = true
	cfg := &Config{
		Policy:  p,
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t}, // 任何远程调用都会直接 t.Fatalf
	}
	env := Put(cfg, "no-such-host-xyz", local, "/tmp/x.txt")
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

// read_only=true 时 Exec 非只读命令在策略层即拒，不得发起 ssh。
func TestExecDeniesNonReadOnlyCommandWhenReadOnly(t *testing.T) {
	t.Parallel()
	p := policy.Default()
	p.ReadOnly = true
	cfg := &Config{
		Policy:  p,
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}
	env := Exec(cfg, "no-such-host-xyz", []string{"systemctl", "restart", "nginx"})
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

// read_only=true 时 Exec 只读命令通过策略检查并抵达 Runner 接缝，无需拉起真实系统 ssh。
func TestExecAllowsReadOnlyCommandWhenReadOnly(t *testing.T) {
	t.Parallel()
	p := policy.Default()
	p.ReadOnly = true
	var gotCmd string
	cfg := &Config{
		Policy:  p,
		Timeout: 2 * time.Second,
		Runner: &fakeRunner{
			t: t,
			sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
				gotCmd = command
				return &runner.ExecResult{ExitCode: 0, Stdout: "Filesystem Size Used\n"}, nil
			},
		},
	}
	env := Exec(cfg, "prod-api", []string{"df", "-h"})
	if !env.OK {
		t.Fatalf("read-only allowed command should succeed via fake runner, got %+v", env.Error)
	}
	if gotCmd != "df -h" {
		t.Fatalf("executed command = %q, want %q", gotCmd, "df -h")
	}
}
