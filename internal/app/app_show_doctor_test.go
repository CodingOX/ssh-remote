package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/runner"
)

// systemEnvFakeExec 复用真实 SystemRunner.EnvStatus 检测本机目录权限，同时拦截 SSHExec 避免外连。
type systemEnvFakeExec struct {
	runner.SystemRunner
	sshExec func(ctx context.Context, opt runner.Options, host, cmd string) (*runner.ExecResult, error)
}

func (s systemEnvFakeExec) SSHExec(ctx context.Context, opt runner.Options, host, cmd string) (*runner.ExecResult, error) {
	return s.sshExec(ctx, opt, host, cmd)
}

// ShowPolicy 在 Default() 上应暴露 write_allowlist 含 /tmp/ 与 max_command_chars=5000。
func TestShowPolicyDefaultIncludesWriteAllowlistAndMaxCommandChars(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Policy: policy.Default(),
	}
	env := ShowPolicy(cfg)
	if !env.OK {
		t.Fatalf("expected ok, got error %+v", env.Error)
	}
	if env.Action != "policy" {
		t.Fatalf("action=%q, want policy", env.Action)
	}

	var result struct {
		PolicyPath       string   `json:"policy_path"`
		CommandTimeout   int64    `json:"command_timeout_ms"`
		MaxOutputBytes   int      `json:"max_output_bytes"`
		MaxFileBytes     int64    `json:"max_file_bytes"`
		MaxCommandChars  int      `json:"max_command_chars"`
		ReadOnly         bool     `json:"read_only"`
		CommandDenylist  []string `json:"command_denylist"`
		CommandAllowlist []string `json:"command_allowlist"`
		WriteAllowlist   []string `json:"write_allowlist"`
		ReadDenylist     []string `json:"read_denylist"`
		LocalDenylist    []string `json:"local_denylist"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if result.MaxCommandChars != 5000 {
		t.Fatalf("max_command_chars=%d, want 5000", result.MaxCommandChars)
	}
	foundTmp := false
	for _, w := range result.WriteAllowlist {
		if w == "/tmp/" {
			foundTmp = true
			break
		}
	}
	if !foundTmp {
		t.Fatalf("write_allowlist=%v, want to include /tmp/", result.WriteAllowlist)
	}
	if result.CommandAllowlist == nil {
		t.Fatal("command_allowlist key missing")
	}
	if len(result.CommandDenylist) == 0 {
		t.Fatal("command_denylist should not be empty for defaults")
	}
}

// Doctor 对夹具 config 中的 prod-api 应填充寻址字段、向 EnvStatus 传递生效 Options 并完成探活。
func TestDoctorProdAPIHostFound(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	content := `
Host prod-api
  User deploy
  HostName 10.0.0.1
  Port 2222
  ProxyJump bastion
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotEnvOpt runner.Options
	var probeCmd string
	cfg := &Config{
		SSHConfig: path,
		Policy:    policy.Default(),
		Timeout:   3 * time.Second,
		Runner: &fakeRunner{
			t: t,
			envStatus: func(opt runner.Options) runner.EnvStatus {
				gotEnvOpt = opt
				return runner.EnvStatus{SSHBinary: true, SCPBinary: true, MuxEnabled: true}
			},
			sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
				probeCmd = command
				return &runner.ExecResult{ExitCode: 0}, nil
			},
		},
	}
	env := Doctor(cfg, "prod-api")
	if !env.OK {
		t.Fatalf("expected ok, got error %+v", env.Error)
	}
	if env.Action != "doctor" {
		t.Fatalf("action=%q, want doctor", env.Action)
	}
	if gotEnvOpt.SSHConfig != path || gotEnvOpt.Timeout != 3*time.Second {
		t.Fatalf("EnvStatus should receive effective runner.Options, got %+v", gotEnvOpt)
	}
	if probeCmd != "true" {
		t.Fatalf("probe cmd=%q want true", probeCmd)
	}

	var result struct {
		SSHBinary  bool   `json:"ssh_binary"`
		SCPBinary  bool   `json:"scp_binary"`
		HostFound  bool   `json:"host_found"`
		User       string `json:"user"`
		Hostname   string `json:"hostname"`
		Port       string `json:"port"`
		ProxyJump  string `json:"proxy_jump"`
		PolicyOK   bool   `json:"policy_ok"`
		MuxEnabled bool   `json:"mux_enabled"`
		Probe      struct {
			ProbeOK bool `json:"probe_ok"`
		} `json:"probe"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if !result.SSHBinary || !result.SCPBinary || !result.HostFound || !result.PolicyOK || !result.MuxEnabled {
		t.Fatalf("unexpected bool flags: %+v", result)
	}
	if result.User != "deploy" || result.Hostname != "10.0.0.1" || result.Port != "2222" || result.ProxyJump != "bastion" {
		t.Fatalf("unexpected address fields: %+v", result)
	}
	if !result.Probe.ProbeOK {
		t.Fatal("expected probe.probe_ok=true")
	}
}

func TestDoctorEnvStatusAndProbeOutcomes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("Host prod-api\n  User deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("missing ssh binary skips probe", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			SSHConfig: path,
			Policy:    policy.Default(),
			Timeout:   2 * time.Second,
			Runner: &fakeRunner{
				t:          t,
				defaultEnv: &runner.EnvStatus{SSHBinary: false, SCPBinary: false, MuxEnabled: false},
				// sshExec 留空：ssh 缺失时不得发起探活
			},
		}
		env := Doctor(cfg, "prod-api")
		if !env.OK {
			t.Fatalf("expected ok, got %+v", env.Error)
		}
		var result map[string]any
		if err := json.Unmarshal(env.Result, &result); err != nil {
			t.Fatal(err)
		}
		if _, hasProbe := result["probe"]; hasProbe {
			t.Fatalf("probe must be omitted when ssh_binary=false, got %+v", result)
		}
	})

	probeCases := []struct {
		name     string
		res      *runner.ExecResult
		wantCode string
	}{
		{"timeout", &runner.ExecResult{ExitCode: -1, TimedOut: true}, response.CodeTimeout},
		{"connect via ConnectErr", &runner.ExecResult{ExitCode: 1, ConnectErr: true}, response.CodeConnect},
		{"remote_exit", &runner.ExecResult{ExitCode: 127}, response.CodeRemoteExit},
	}
	for _, tc := range probeCases {
		t.Run("probe/"+tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Config{
				SSHConfig: path,
				Policy:    policy.Default(),
				Timeout:   2 * time.Second,
				Runner: &fakeRunner{
					t: t,
					sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
						return tc.res, nil
					},
				},
			}
			env := Doctor(cfg, "prod-api")
			if !env.OK {
				t.Fatalf("doctor envelope should stay ok even when probe fails, got %+v", env.Error)
			}
			var result struct {
				Probe struct {
					ProbeOK        bool   `json:"probe_ok"`
					ProbeErrorCode string `json:"probe_error_code"`
				} `json:"probe"`
			}
			if err := json.Unmarshal(env.Result, &result); err != nil {
				t.Fatal(err)
			}
			if result.Probe.ProbeOK || result.Probe.ProbeErrorCode != tc.wantCode {
				t.Fatalf("probe=%+v want probe_ok=false code=%s", result.Probe, tc.wantCode)
			}
		})
	}
}

func TestDoctorMuxEnabledFalseWhenCacheUnwritable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("Host prod-api\n  User deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", blocked)

	cfg := &Config{
		SSHConfig: path,
		Policy:    policy.Default(),
		Timeout:   2 * time.Second,
		Runner: systemEnvFakeExec{
			sshExec: func(ctx context.Context, opt runner.Options, host, cmd string) (*runner.ExecResult, error) {
				return &runner.ExecResult{ExitCode: 0}, nil
			},
		},
	}
	env := Doctor(cfg, "prod-api")
	if !env.OK {
		t.Fatalf("expected ok, got %+v", env.Error)
	}
	var result struct {
		MuxEnabled bool `json:"mux_enabled"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.MuxEnabled {
		t.Fatal("mux_enabled=true, want false when cache is not writable")
	}
}

func TestDoctorUnknownHostNoProbe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("Host other\n  User u\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := &Config{
		SSHConfig: path,
		Policy:    policy.Default(),
		Timeout:   2 * time.Second,
		Runner:    &fakeRunner{t: t}, // 若误触发 SSHExec 会直接失败
	}
	env := Doctor(cfg, "no-such-host-xyz")
	if env.OK {
		t.Fatal("expected failure for unknown host")
	}
	if env.Error == nil || env.Error.Code != response.CodeUsage {
		t.Fatalf("want usage, got %+v", env.Error)
	}

	var result struct {
		HostFound bool `json:"host_found"`
	}
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if result.HostFound {
		t.Fatal("host_found=true, want false")
	}
}

func TestDoctorEmptyHostUsage(t *testing.T) {
	t.Parallel()
	cfg := &Config{Policy: policy.Default(), Timeout: 2 * time.Second, Runner: &fakeRunner{t: t}}
	env := Doctor(cfg, "")
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodeUsage {
		t.Fatalf("want usage, got %+v", env.Error)
	}
}

func TestConfigLoadPolicyIsIdempotent(t *testing.T) {
	t.Parallel()
	badPolicy := filepath.Join(t.TempDir(), "broken.toml")
	if err := os.WriteFile(badPolicy, []byte("unknown_key_xyz = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	existing := policy.Default()
	existing.ReadOnly = true
	cfg := &Config{
		PolicyPath: badPolicy,
		Policy:     existing,
	}
	// Policy 已存在时 LoadPolicy 应直接复用而非重复读盘覆盖
	if err := cfg.LoadPolicy(); err != nil {
		t.Fatalf("idempotent LoadPolicy should reuse existing Policy, got err: %v", err)
	}
	if cfg.Policy != existing || !cfg.Policy.ReadOnly {
		t.Fatal("existing Policy pointer/state must be preserved")
	}

	// PolicyPath 为空时幂等调用仍补齐默认路径
	cfgNoPath := &Config{Policy: existing}
	if err := cfgNoPath.LoadPolicy(); err != nil {
		t.Fatalf("LoadPolicy without path: %v", err)
	}
	if cfgNoPath.PolicyPath != policy.DefaultPolicyPath() {
		t.Fatalf("PolicyPath=%q want %q", cfgNoPath.PolicyPath, policy.DefaultPolicyPath())
	}
}

func TestShowPolicyReturnsUsageOnBrokenPolicyFile(t *testing.T) {
	t.Parallel()
	badPolicy := filepath.Join(t.TempDir(), "broken.toml")
	if err := os.WriteFile(badPolicy, []byte("unknown_key_xyz = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := ShowPolicy(&Config{PolicyPath: badPolicy})
	if env.OK {
		t.Fatal("expected failure on broken policy.toml")
	}
	if env.Error == nil || env.Error.Code != response.CodeUsage {
		t.Fatalf("want error.code=%s (consistent with CLI entry), got %+v", response.CodeUsage, env.Error)
	}
	if env.Meta.TimeoutMs != policy.Default().CommandTimeoutMs {
		t.Fatalf("meta.timeout_ms=%d want default %d", env.Meta.TimeoutMs, policy.Default().CommandTimeoutMs)
	}
}

func TestDoctorSafeWhenPolicyNil(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("Host prod-api\n  User deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		SSHConfig: path,
		Policy:    nil,
		Runner: &fakeRunner{
			t: t,
			sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
				return &runner.ExecResult{ExitCode: 0}, nil
			},
		},
	}
	env := Doctor(cfg, "prod-api")
	if !env.OK {
		t.Fatalf("expected ok with nil Policy, got %+v", env.Error)
	}
	if env.Meta.TimeoutMs != policy.Default().CommandTimeoutMs {
		t.Fatalf("meta.timeout_ms=%d want %d", env.Meta.TimeoutMs, policy.Default().CommandTimeoutMs)
	}
	var res struct {
		PolicyOK bool `json:"policy_ok"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.PolicyOK {
		t.Fatal("policy_ok=true, want false when Policy is nil")
	}
}
