package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CodingOX/ssh-remote/internal/app"
	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/runner"
)

type fakeSetupRunner struct {
	envStatus runner.EnvStatus
	probeErr  bool
	execCalls int
}

func (f *fakeSetupRunner) SSHExec(_ context.Context, _ runner.Options, _ string, _ string) (*runner.ExecResult, error) {
	f.execCalls++
	if f.probeErr {
		return &runner.ExecResult{ExitCode: 255, ConnectErr: true, Stderr: "connection refused"}, nil
	}
	return &runner.ExecResult{ExitCode: 0}, nil
}

func (f *fakeSetupRunner) SCPGet(_ context.Context, _ runner.Options, _, _, _ string) (*runner.ExecResult, error) {
	return &runner.ExecResult{ExitCode: 0}, nil
}

func (f *fakeSetupRunner) SCPPut(_ context.Context, _ runner.Options, _, _, _ string) (*runner.ExecResult, error) {
	return &runner.ExecResult{ExitCode: 0}, nil
}

func (f *fakeSetupRunner) EnvStatus(_ runner.Options) runner.EnvStatus {
	return f.envStatus
}

func TestRenderPolicyTemplatesPassStrictPolicyLoad(t *testing.T) {
	for _, tc := range []struct {
		mode         string
		wantReadOnly bool
	}{
		{"default", false},
		{"readonly", true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			content, err := RenderPolicyTemplate(tc.mode)
			if err != nil {
				t.Fatalf("RenderPolicyTemplate(%s): %v", tc.mode, err)
			}
			p := filepath.Join(t.TempDir(), "policy.toml")
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			pol, err := policy.Load(p)
			if err != nil {
				t.Fatalf("policy.Load(%s): %v", tc.mode, err)
			}
			if pol.ReadOnly != tc.wantReadOnly {
				t.Fatalf("read_only=%v want %v", pol.ReadOnly, tc.wantReadOnly)
			}
		})
	}
}

func TestRunInstallSkillNonTTYGuardsAndList(t *testing.T) {
	tmp := t.TempDir()
	env := Env{HomeDir: tmp, WorkDir: tmp, GOOS: "darwin"}

	// 1) 非 TTY 且无 --yes / --dry-run / --list 必须立即报 usage 不阻塞
	envResp := RunInstallSkill(InstallSkillOptions{Env: env})
	if envResp.OK || envResp.Error == nil || envResp.Error.Code != response.CodeUsage {
		t.Fatalf("expected usage error in non-TTY, got ok=%v err=%+v", envResp.OK, envResp.Error)
	}

	// 2) --list 只读返回全部 8 个内置目标
	listResp := RunInstallSkill(InstallSkillOptions{Env: env, ListOnly: true})
	if !listResp.OK || listResp.Action != "install-skill" {
		t.Fatalf("list failed: %+v", listResp)
	}
	var payload struct {
		Targets []Target `json:"targets"`
	}
	if err := json.Unmarshal(listResp.Result, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Targets) != len(BuiltinTargetIDs()) {
		t.Fatalf("targets=%d want %d", len(payload.Targets), len(BuiltinTargetIDs()))
	}
}

func TestRunInitNonInteractiveFullFlowWithFakeRunner(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	work := filepath.Join(tmp, "work")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	sshCfg := filepath.Join(home, ".ssh", "config")
	if err := os.WriteFile(sshCfg, []byte("Host prod-api\n  HostName 10.0.0.8\n  User ops\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fr := &fakeSetupRunner{
		envStatus: runner.EnvStatus{SSHBinary: true, SCPBinary: true, MuxEnabled: true},
	}
	cfg := &app.Config{Runner: fr}
	env := Env{HomeDir: home, WorkDir: work, GOOS: "darwin"}

	// 1) --dry-run 不落盘、不发远端探测
	dryResp := RunInit(cfg, InitOptions{
		Env:        env,
		Targets:    []string{"claude", "codex"},
		PolicyMode: "readonly",
		DoctorHost: "prod-api",
		DryRun:     true,
	})
	if !dryResp.OK || dryResp.Action != "init" {
		t.Fatalf("dry-run init failed: %+v", dryResp)
	}
	if fr.execCalls != 0 {
		t.Fatalf("dry-run must not execute remote probe, got %d calls", fr.execCalls)
	}
	if pathExists(filepath.Join(home, ".config", "ssh-remote", "policy.toml")) {
		t.Fatal("dry-run must not write policy.toml")
	}

	// 2) --yes 实际执行四步
	runResp := RunInit(cfg, InitOptions{
		Env:        env,
		Targets:    []string{"claude", "antigravity"},
		PolicyMode: "readonly",
		DoctorHost: "prod-api",
		Yes:        true,
	})
	if !runResp.OK {
		t.Fatalf("init --yes failed: %+v", runResp.Error)
	}
	if fr.execCalls != 1 {
		t.Fatalf("expected 1 doctor probe call, got %d", fr.execCalls)
	}
	if !pathExists(filepath.Join(home, ".claude", "skills", "ssh-remote", "SKILL.md")) {
		t.Fatal("claude skill not installed")
	}
	if !pathExists(filepath.Join(home, ".gemini", "config", "skills", "ssh-remote", "SKILL.md")) {
		t.Fatal("antigravity skill not installed")
	}

	policyPath := filepath.Join(home, ".config", "ssh-remote", "policy.toml")
	pol, err := policy.Load(policyPath)
	if err != nil {
		t.Fatalf("generated policy invalid: %v", err)
	}
	if !pol.ReadOnly {
		t.Fatal("expected generated readonly policy to have ReadOnly=true")
	}

	// 3) 再次 --yes 无 --force 不得覆盖已存在的 policy.toml
	if err := os.WriteFile(policyPath, []byte("command_timeout_ms = 9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keepResp := RunInit(cfg, InitOptions{
		Env:        env,
		SkipSkill:  true,
		SkipDoctor: true,
		PolicyMode: "readonly",
		Yes:        true,
	})
	if !keepResp.OK {
		t.Fatalf("second init failed: %+v", keepResp.Error)
	}
	pol2, err := policy.Load(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	if pol2.CommandTimeoutMs != 9999 || pol2.ReadOnly {
		t.Fatalf("existing policy.toml should be preserved without --force, got %+v", pol2)
	}
}

func TestRunInitInteractiveWizardFlow(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	work := filepath.Join(tmp, "work")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"),
		[]byte("Host staging\n  HostName 10.1.2.3\n  User ubuntu\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 模拟人类终端交互：
	// 1. Skill 选择：回车使用默认探测到的 Cursor
	// 2. 确认写入 Skill：y
	// 3. policy.toml 选择：2（标准注释模板）
	// 4. doctor 选择：1（staging）
	input := strings.NewReader("\ny\n2\n1\n")
	var errBuf bytes.Buffer
	fr := &fakeSetupRunner{
		envStatus: runner.EnvStatus{SSHBinary: true, SCPBinary: true, MuxEnabled: true},
	}

	resp := RunInit(&app.Config{Runner: fr}, InitOptions{
		Env:         Env{HomeDir: home, WorkDir: work, GOOS: "darwin"},
		Interactive: true,
		In:          input,
		ErrOut:      &errBuf,
	})
	if !resp.OK {
		t.Fatalf("interactive init failed: %+v", resp.Error)
	}
	if !pathExists(filepath.Join(home, ".cursor", "skills", "ssh-remote", "SKILL.md")) {
		t.Fatal("expected cursor skill installed from interactive default")
	}
	if !pathExists(filepath.Join(home, ".config", "ssh-remote", "policy.toml")) {
		t.Fatal("expected standard policy.toml created")
	}
	if fr.execCalls != 1 {
		t.Fatalf("expected 1 doctor probe call, got %d", fr.execCalls)
	}
	// 验证交互文本全部写入 stderr 缓冲
	if !strings.Contains(errBuf.String(), "[1/4]") || !strings.Contains(errBuf.String(), "[4/4]") {
		t.Fatalf("expected 4-step wizard prompts on stderr, got:\n%s", errBuf.String())
	}
}
