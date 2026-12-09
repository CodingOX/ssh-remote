package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CodingOX/ssh-remote/internal/app"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/setup"
	"github.com/CodingOX/ssh-remote/internal/version"
)

func TestUsageEnvRetriableFalse(t *testing.T) {
	env := usageEnv("exec", "usage: exec <host> -- <command...>")

	if env.Retriable {
		t.Fatal("want Retriable=false on usage envelope")
	}

	var buf bytes.Buffer
	if err := response.Write(&buf, env); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["retriable"] != false {
		t.Fatalf("json retriable: got %v want false", m["retriable"])
	}
}

func TestParseDoctorMissingHost(t *testing.T) {
	_, err := parseDoctor(&app.Config{}, nil)
	if err == nil {
		t.Fatal("want error when host missing")
	}
	if !strings.Contains(err.Error(), "doctor") {
		t.Fatalf("error: got %q want doctor usage hint", err.Error())
	}
}

func TestVersionEnv(t *testing.T) {
	env := versionEnv()

	if !env.OK {
		t.Fatalf("ok: got false want true")
	}
	if env.Action != "version" {
		t.Fatalf("action: got %q want version", env.Action)
	}
	if env.Error != nil {
		t.Fatalf("error: got %v want nil", env.Error)
	}
	if env.Meta.Version != version.Version {
		t.Fatalf("meta.version: got %q want %q", env.Meta.Version, version.Version)
	}

	var result map[string]string
	if err := json.Unmarshal(env.Result, &result); err != nil {
		t.Fatal(err)
	}
	if got := result["version"]; got != version.Version {
		t.Fatalf("result.version: got %q want %q", got, version.Version)
	}

	var buf bytes.Buffer
	if err := response.Write(&buf, env); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["ok"] != true || m["action"] != "version" {
		t.Fatalf("json shape: %v", m)
	}
	if m["error"] != nil {
		t.Fatalf("json error: got %v want null", m["error"])
	}
	if m["retriable"] != false {
		t.Fatalf("json retriable: got %v want false", m["retriable"])
	}
	if env.Retriable {
		t.Fatal("version envelope should have retriable=false")
	}
	meta := m["meta"].(map[string]any)
	if meta["version"] != version.Version {
		t.Fatalf("json meta.version: got %v want %q", meta["version"], version.Version)
	}
}

func TestParseGlobalVersionAndHelpFlags(t *testing.T) {
	_, args, err := parseGlobal([]string{"--version"})
	if err != nil {
		t.Fatalf("parseGlobal --version: %v", err)
	}
	if len(args) != 1 || args[0] != "version" {
		t.Fatalf("args=%v want [version]", args)
	}
	_, args, err = parseGlobal([]string{"-V"})
	if err != nil {
		t.Fatalf("parseGlobal -V: %v", err)
	}
	if len(args) != 1 || args[0] != "version" {
		t.Fatalf("args=%v want [version]", args)
	}
	if !isMetaSub("version") || !isMetaSub("help") {
		t.Fatal("isMetaSub should accept version and help")
	}
	if isMetaSub("exec") {
		t.Fatal("isMetaSub should not accept exec")
	}
}

func TestParseExecAcceptsFlagsInNaturalPositions(t *testing.T) {
	cases := []struct {
		name        string
		initWorkdir string
		args        []string
		wantHost    string
		wantWorkdir string
		wantTimeout time.Duration
		wantConfig  string
		wantPolicy  string
		wantStdin   bool
		wantCmd     []string
	}{
		{
			name:        "workdir after host before sep",
			args:        []string{"prod-api", "--workdir", "/var/log/nginx", "--", "tail", "-n", "50", "error.log"},
			wantHost:    "prod-api",
			wantWorkdir: "/var/log/nginx",
			wantCmd:     []string{"tail", "-n", "50", "error.log"},
		},
		{
			name:        "flags before host",
			args:        []string{"--workdir", "/tmp", "--timeout", "30s", "prod-api", "--", "pwd"},
			wantHost:    "prod-api",
			wantWorkdir: "/tmp",
			wantTimeout: 30 * time.Second,
			wantCmd:     []string{"pwd"},
		},
		{
			name:        "flag=value forms without sep",
			args:        []string{"h", "--workdir=/opt", "--timeout=15s", "--config=/c", "--policy=/p", "ls", "-la"},
			wantHost:    "h",
			wantWorkdir: "/opt",
			wantTimeout: 15 * time.Second,
			wantConfig:  "/c",
			wantPolicy:  "/p",
			wantCmd:     []string{"ls", "-la"},
		},
		{
			name:        "later flag overrides global flag",
			initWorkdir: "/old",
			args:        []string{"h", "--workdir", "/new", "--", "pwd"},
			wantHost:    "h",
			wantWorkdir: "/new",
			wantCmd:     []string{"pwd"},
		},
		{
			name:        "stdin after host with workdir",
			args:        []string{"prod-api", "--workdir", "/var/log", "--stdin"},
			wantHost:    "prod-api",
			wantWorkdir: "/var/log",
			wantStdin:   true,
		},
		{
			name:        "stdin before host",
			args:        []string{"--stdin", "--timeout", "10s", "prod-api"},
			wantHost:    "prod-api",
			wantTimeout: 10 * time.Second,
			wantStdin:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &app.Config{Workdir: tc.initWorkdir}
			spec, err := parseExec(cfg, tc.args)
			if err != nil {
				t.Fatalf("args=%v: unexpected error %v", tc.args, err)
			}
			if spec.host != tc.wantHost {
				t.Fatalf("host=%q want %q", spec.host, tc.wantHost)
			}
			if cfg.Workdir != tc.wantWorkdir {
				t.Fatalf("workdir=%q want %q", cfg.Workdir, tc.wantWorkdir)
			}
			if cfg.Timeout != tc.wantTimeout {
				t.Fatalf("timeout=%v want %v", cfg.Timeout, tc.wantTimeout)
			}
			if cfg.SSHConfig != tc.wantConfig {
				t.Fatalf("config=%q want %q", cfg.SSHConfig, tc.wantConfig)
			}
			if cfg.PolicyPath != tc.wantPolicy {
				t.Fatalf("policy=%q want %q", cfg.PolicyPath, tc.wantPolicy)
			}
			if spec.useStdin != tc.wantStdin {
				t.Fatalf("useStdin=%v want %v", spec.useStdin, tc.wantStdin)
			}
			if strings.Join(spec.cmdParts, "\x00") != strings.Join(tc.wantCmd, "\x00") {
				t.Fatalf("cmd=%v want %v", spec.cmdParts, tc.wantCmd)
			}
		})
	}
}

func TestParseExecMisplacedFlagAfterSep(t *testing.T) {
	// 若仍把本 CLI 旗标误放在 `--` 之后的首参位置，应提前给出清晰 usage 错误。
	cases := []struct {
		name string
		args []string
		flag string
	}{
		{"workdir after sep", []string{"h", "--", "--workdir", "/tmp", "--", "pwd"}, "--workdir"},
		{"timeout after sep", []string{"h", "--", "--timeout", "30s", "--", "pwd"}, "--timeout"},
		{"config after sep", []string{"h", "--", "--config", "/x", "--", "pwd"}, "--config"},
		{"policy after sep", []string{"h", "--", "--policy", "/x", "--", "pwd"}, "--policy"},
		{"flag=value after sep", []string{"h", "--", "--workdir=/tmp", "--", "pwd"}, "--workdir"},
		{"stdin after sep", []string{"h", "--", "--stdin"}, "--stdin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseExec(&app.Config{}, tc.args)
			if err == nil {
				t.Fatalf("args=%v: want usage error, got nil", tc.args)
			}
			if !strings.Contains(err.Error(), tc.flag) {
				t.Fatalf("error %q should name flag %s", err.Error(), tc.flag)
			}
			if !strings.Contains(err.Error(), "before --") {
				t.Fatalf("error %q should explain placement before --", err.Error())
			}
		})
	}
}

func TestParseExecAllowsRemoteFlags(t *testing.T) {
	// 反向约束：远端命令内部合法出现同名旗标不得被误伤。
	cases := [][]string{
		{"h", "--", "docker", "run", "--timeout", "30", "img"},
		{"h", "docker", "run", "--timeout", "30", "img"},
		{"h", "--", "cmd", "--workdir", "/x"},
		{"h", "--", "--help"},
		{"h", "--", "date", "+%F"},
	}
	for _, args := range cases {
		spec, err := parseExec(&app.Config{}, args)
		if err != nil {
			t.Fatalf("args=%v: unexpected error %v", args, err)
		}
		if spec.host != "h" {
			t.Fatalf("args=%v: host=%q want h", args, spec.host)
		}
		if len(spec.cmdParts) == 0 {
			t.Fatalf("args=%v: empty command", args)
		}
	}
}

func TestParseExecValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"missing host", nil, "usage:"},
		{"sep without host", []string{"--", "pwd"}, "usage:"},
		{"missing command", []string{"h"}, "command is required"},
		{"only sep", []string{"h", "--"}, "command is required"},
		{"stdin with command", []string{"h", "--stdin", "--", "pwd"}, "--stdin cannot be combined"},
		{"stdin with bare command", []string{"h", "--stdin", "pwd"}, "--stdin cannot be combined"},
		{"missing workdir value", []string{"h", "--workdir"}, "missing value for --workdir"},
		{"missing workdir value before sep", []string{"h", "--workdir", "--", "pwd"}, "missing value for --workdir"},
		{"unknown flag before host", []string{"--bogus", "h", "--", "pwd"}, "unknown flag"},
		{"unknown flag before sep", []string{"h", "--workdr", "/tmp", "--", "pwd"}, "unknown flag"},
		{"non-positive timeout", []string{"h", "--timeout", "0s", "--", "pwd"}, "must be positive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseExec(&app.Config{}, tc.args)
			if err == nil {
				t.Fatalf("args=%v: want error containing %q, got nil", tc.args, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("args=%v: error %q want substring %q", tc.args, err.Error(), tc.wantSub)
			}
		})
	}
}

func TestParseOtherSubcommandsAcceptPostFlags(t *testing.T) {
	cfg := &app.Config{}
	host, remote, local, err := parseGet(cfg, []string{"prod", "/var/log/a.log", "/tmp/a.log", "--timeout", "20s"})
	if err != nil {
		t.Fatalf("parseGet: %v", err)
	}
	if host != "prod" || remote != "/var/log/a.log" || local != "/tmp/a.log" || cfg.Timeout != 20*time.Second {
		t.Fatalf("parseGet mismatch: host=%q remote=%q local=%q timeout=%v", host, remote, local, cfg.Timeout)
	}

	// 支持 `--` 后接 `-` 开头文件名
	cfg = &app.Config{}
	host, remote, local, err = parseGet(cfg, []string{"--timeout", "5s", "prod", "--", "-weird.log", "/tmp/w"})
	if err != nil || host != "prod" || remote != "-weird.log" || local != "/tmp/w" {
		t.Fatalf("parseGet with --: err=%v host=%q remote=%q local=%q", err, host, remote, local)
	}

	cfg = &app.Config{}
	host, local, remote, err = parsePut(cfg, []string{"--policy", "/p.toml", "prod", "./a.sh", "/tmp/a.sh"})
	if err != nil || host != "prod" || local != "./a.sh" || remote != "/tmp/a.sh" || cfg.PolicyPath != "/p.toml" {
		t.Fatalf("parsePut: err=%v host=%q local=%q remote=%q policy=%q", err, host, local, remote, cfg.PolicyPath)
	}

	cfg = &app.Config{}
	host, err = parseDoctor(cfg, []string{"prod", "--config", "/ssh/cfg", "--timeout=8s"})
	if err != nil || host != "prod" || cfg.SSHConfig != "/ssh/cfg" || cfg.Timeout != 8*time.Second {
		t.Fatalf("parseDoctor: err=%v host=%q config=%q timeout=%v", err, host, cfg.SSHConfig, cfg.Timeout)
	}
}

func TestExecuteCLIPostPolicyFlagTakesEffect(t *testing.T) {
	// 验证放在子命令之后的 `--policy` 会在 LoadPolicy 之前生效。
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.toml")
	if err := os.WriteFile(policyPath, []byte("read_only = true\ncommand_timeout_ms = 12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := executeCLI(&app.Config{}, "policy", []string{"--policy", policyPath}, nil, false)
	if !env.OK {
		t.Fatalf("policy failed: %+v", env.Error)
	}
	var res map[string]any
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res["read_only"] != true {
		t.Fatalf("read_only=%v want true", res["read_only"])
	}
	if res["policy_path"] != policyPath {
		t.Fatalf("policy_path=%v want %q", res["policy_path"], policyPath)
	}
}

func TestExecuteCLIHostsPostConfigFlag(t *testing.T) {
	dir := t.TempDir()
	sshCfg := filepath.Join(dir, "ssh_config")
	if err := os.WriteFile(sshCfg, []byte("Host demo-box\n  HostName 10.0.0.1\n  User ops\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := executeCLI(&app.Config{}, "hosts", []string{"--config", sshCfg}, nil, false)
	if !env.OK {
		t.Fatalf("hosts failed: %+v", env.Error)
	}
	var res struct {
		Hosts []map[string]string `json:"hosts"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Hosts) != 1 || res.Hosts[0]["name"] != "demo-box" {
		t.Fatalf("hosts=%+v want [demo-box]", res.Hosts)
	}
}

func TestReadCommandFromStdin(t *testing.T) {
	cmd, err := readCommandFromStdin(
		strings.NewReader("psql -c 'SELECT name FROM pg_available_extensions'\n"),
		false,
		5000,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "psql -c 'SELECT name FROM pg_available_extensions'"
	if cmd != want {
		t.Fatalf("got %q want %q", cmd, want)
	}

	// 恰好等于 maxChars 且带末尾换行时应保留完整命令
	exact := strings.Repeat("a", 50)
	cmd, err = readCommandFromStdin(strings.NewReader(exact+"\n"), false, 50)
	if err != nil || cmd != exact {
		t.Fatalf("exact length: cmd=%q err=%v", cmd, err)
	}

	// Windows CRLF 多行管道输入须统一归一化为 LF，避免中间行残留 \r 导致远端 shell 报错
	cmd, err = readCommandFromStdin(strings.NewReader("echo first\r\necho second\r\n"), false, 5000)
	if err != nil || cmd != "echo first\necho second" {
		t.Fatalf("crlf multiline: cmd=%q err=%v", cmd, err)
	}

	// TTY / 字符设备立即报 usage
	if _, err := readCommandFromStdin(strings.NewReader("uptime\n"), true, 5000); err == nil {
		t.Fatal("want error when stdin is char device")
	}
	// 空或仅空白报 usage
	if _, err := readCommandFromStdin(strings.NewReader("   \n\t\n"), false, 5000); err == nil {
		t.Fatal("want error on whitespace-only stdin")
	}
	// NUL 字节报 usage
	if _, err := readCommandFromStdin(strings.NewReader("echo hi\x00"), false, 5000); err == nil {
		t.Fatal("want error on NUL byte in stdin")
	}
}

func TestExecuteCLIExecStdinEnforcesPolicy(t *testing.T) {
	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.toml")
	if err := os.WriteFile(policyPath, []byte("read_only = true\nmax_command_chars = 64\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) 黑名单拦截
	env := executeCLI(
		&app.Config{},
		"exec",
		[]string{"prod-api", "--stdin"},
		strings.NewReader("rm -rf /\n"),
		false,
	)
	if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("denylist via stdin: got ok=%v err=%+v want policy_denied", env.OK, env.Error)
	}

	// 2) 只读模式拦截多行注入（即使首行是 ls）
	env = executeCLI(
		&app.Config{},
		"exec",
		[]string{"prod-api", "--policy", policyPath, "--stdin"},
		strings.NewReader("ls\nrm -rf /tmp/x\n"),
		false,
	)
	if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("readonly multiline via stdin: got ok=%v err=%+v want policy_denied", env.OK, env.Error)
	}

	// 3) 超过 max_command_chars 报 policy_denied（并有界读取不 OOM）
	env = executeCLI(
		&app.Config{},
		"exec",
		[]string{"prod-api", "--policy", policyPath, "--stdin"},
		strings.NewReader(strings.Repeat("a", 10000)+"\n"),
		false,
	)
	if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("oversized stdin: got ok=%v err=%+v want policy_denied", env.OK, env.Error)
	}

	// 4) stdin 为字符设备报 usage
	env = executeCLI(
		&app.Config{},
		"exec",
		[]string{"prod-api", "--stdin"},
		strings.NewReader("uptime\n"),
		true,
	)
	if env.OK || env.Error == nil || env.Error.Code != response.CodeUsage {
		t.Fatalf("char device stdin: got ok=%v err=%+v want usage", env.OK, env.Error)
	}
}

func TestParseInstallSkillAndInitFlags(t *testing.T) {
	sOpt, err := parseInstallSkill([]string{"--target", "claude,codex", "--dir=/tmp/custom", "--dry-run", "-y"})
	if err != nil {
		t.Fatalf("parseInstallSkill: %v", err)
	}
	if len(sOpt.Targets) != 1 || sOpt.Targets[0] != "claude,codex" || len(sOpt.CustomDirs) != 1 || !sOpt.DryRun || !sOpt.Yes {
		t.Fatalf("unexpected install-skill opt: %+v", sOpt)
	}
	if _, err := parseInstallSkill([]string{"--unknown"}); err == nil {
		t.Fatal("want error on unknown install-skill flag")
	}
	if _, err := parseInstallSkill([]string{"extra-pos"}); err == nil {
		t.Fatal("want error on positional arg for install-skill")
	}

	cfg := &app.Config{}
	iOpt, err := parseInit(cfg, []string{
		"--config", "/tmp/sshcfg",
		"--policy", "/tmp/p.toml",
		"--target=antigravity,cursor",
		"--policy-mode", "readonly",
		"--doctor", "prod-api",
		"--force",
		"--yes",
	})
	if err != nil {
		t.Fatalf("parseInit: %v", err)
	}
	if cfg.SSHConfig != "/tmp/sshcfg" || cfg.PolicyPath != "/tmp/p.toml" {
		t.Fatalf("global flags not applied to cfg: %+v", cfg)
	}
	if iOpt.PolicyMode != "readonly" || iOpt.DoctorHost != "prod-api" || !iOpt.Force || !iOpt.Yes {
		t.Fatalf("unexpected init opt: %+v", iOpt)
	}
}

func TestInstallSkillAndInitBypassBrokenPolicy(t *testing.T) {
	// 与 version/help 一致：损坏的 policy.toml 不得阻断 install-skill 或 init 入口。
	dir := t.TempDir()
	badPolicy := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(badPolicy, []byte("unknown_key_xyz = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := setup.Env{HomeDir: dir, WorkDir: dir, GOOS: "darwin"}
	var errBuf bytes.Buffer

	res1 := executeCLIWithIO(&app.Config{PolicyPath: badPolicy}, "install-skill", []string{"--list"}, nil, false, &errBuf, env)
	if !res1.OK || res1.Action != "install-skill" {
		t.Fatalf("install-skill --list blocked by broken policy: %+v", res1)
	}

	res2 := executeCLIWithIO(&app.Config{PolicyPath: badPolicy}, "init", []string{"--dry-run", "--skip-skill", "--skip-doctor"}, nil, false, &errBuf, env)
	if !res2.OK || res2.Action != "init" {
		t.Fatalf("init --dry-run blocked by broken policy: %+v", res2)
	}
	var initPayload map[string]any
	if err := json.Unmarshal(res2.Result, &initPayload); err != nil {
		t.Fatal(err)
	}
	polSection := initPayload["policy"].(map[string]any)
	if polSection["valid"] != false {
		t.Fatalf("expected broken policy to be reported as valid=false, got %+v", polSection)
	}
}
