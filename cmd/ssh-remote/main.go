// ssh-remote：Skill 友好的 OpenSSH 薄封装 CLI（Spec S2）。
package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/CodingOX/ssh-remote/internal/app"
	"github.com/CodingOX/ssh-remote/internal/audit"
	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/setup"
	"github.com/CodingOX/ssh-remote/internal/version"
)

// execSpec 保存 exec 子命令解析后的目标与命令来源。
type execSpec struct {
	host     string
	cmdParts []string
	useStdin bool
}

// cliRuntime 聚合单次 CLI 调用的外部 I/O 与依赖注入点，便于 runCLI 端到端单测。
type cliRuntime struct {
	stdin          io.Reader
	stdinIsCharDev bool
	errOut         io.Writer
	setupEnv       setup.Env
	runner         app.Runner // 为 nil 时由 app 默认使用 runner.SystemRunner
}

// cliOutcome 表示一次 CLI 调度的最终出口：help 写 stderr 并以 0 退出，其余一律写单 JSON 到 stdout。
type cliOutcome struct {
	helpText string
	env      response.Envelope
}

// cliInvocation 描述解析完成后的单个可执行子命令，将解析与策略加载/执行彻底解耦。
// run 返回响应信封与供审计脱敏的原始操作描述（无需审计的子命令可返回空串）。
type cliInvocation struct {
	sub         string
	needsPolicy bool
	isHelp      bool
	run         func(cfg *app.Config, rt cliRuntime) (response.Envelope, string)
}

func main() {
	out := runCLI(os.Args[1:], cliRuntime{
		stdin:          os.Stdin,
		stdinIsCharDev: isCharDevice(os.Stdin),
		errOut:         os.Stderr,
		setupEnv:       setup.DefaultEnv(),
	})
	if out.helpText != "" {
		fmt.Fprint(os.Stderr, out.helpText)
		os.Exit(0)
	}
	response.WriteAndExit(out.env)
}

// runCLI 是完整 argv 的统一可测入口：依次解析前置全局旗标、子命令与后置旗标，
// 按子命令契约决定是否加载 policy.toml（version / help / init / install-skill 绝不被坏配置阻断）。
func runCLI(argv []string, rt cliRuntime) cliOutcome {
	cfg, args, err := parseGlobal(argv)
	if err != nil {
		return cliOutcome{env: usageEnv("usage", err.Error())}
	}
	if len(args) == 0 {
		return cliOutcome{env: usageEnv("usage", "subcommand required: init | install-skill | hosts | exec | get | put | policy | doctor")}
	}
	cfg.Runner = rt.runner
	return runInvocation(cfg, args[0], args[1:], rt)
}

// executeCLI 先解析子命令及后置旗标，再按需加载 policy 并分派执行。
func executeCLI(cfg *app.Config, sub string, rest []string, stdin io.Reader, stdinIsCharDev bool) response.Envelope {
	return executeCLIWithIO(cfg, sub, rest, stdin, stdinIsCharDev, os.Stderr, setup.DefaultEnv())
}

// executeCLIWithIO 允许测试注入 stderr 缓冲与隔离路径环境，避免污染真实 $HOME。
func executeCLIWithIO(cfg *app.Config, sub string, rest []string, stdin io.Reader, stdinIsCharDev bool, errOut io.Writer, env setup.Env) response.Envelope {
	return runInvocation(cfg, sub, rest, cliRuntime{
		stdin:          stdin,
		stdinIsCharDev: stdinIsCharDev,
		errOut:         errOut,
		setupEnv:       env,
		runner:         cfg.Runner,
	}).env
}

// runInvocation 执行已切分子命令后的单阶段解析、按需策略加载、分派与可选审计落盘。
func runInvocation(cfg *app.Config, sub string, rest []string, rt cliRuntime) cliOutcome {
	inv, err := parseInvocation(cfg, sub, rest)
	if err != nil {
		return cliOutcome{env: usageEnv(sub, err.Error())}
	}
	if inv.isHelp {
		return cliOutcome{helpText: helpText()}
	}
	if inv.needsPolicy {
		if err := cfg.LoadPolicy(); err != nil {
			return cliOutcome{env: response.Fail(inv.sub, response.CodeUsage, "policy: "+err.Error(), response.MetaOptions{}, nil)}
		}
	}
	start := time.Now()
	env, auditCmd := inv.run(cfg, rt)
	if inv.needsPolicy && cfg.Policy != nil {
		writeAuditIfEnabled(cfg.Policy.AuditLog, env, auditCmd, time.Since(start), rt.errOut)
	}
	return cliOutcome{env: env}
}

// writeAuditIfEnabled 在 policy.audit_log 非空时追加脱敏 JSONL 审计记录；
// 写入失败仅向 stderr 输出告警，绝不破坏 stdout 的单 JSON 合同。
func writeAuditIfEnabled(rawPath string, env response.Envelope, rawCmd string, dur time.Duration, errOut io.Writer) {
	auditPath := audit.ExpandPath(rawPath)
	if auditPath == "" {
		return
	}
	rec := audit.RecordFromEnvelope(env, rawCmd, dur)
	if err := audit.Append(auditPath, rec, audit.DefaultMaxSize, audit.DefaultKeep); err != nil {
		if errOut == nil {
			errOut = os.Stderr
		}
		fmt.Fprintf(errOut, "warning: audit log write failed: %v\n", err)
	}
}

// parseInvocation 将单个子命令及其参数解析为类型化 cliInvocation，
// 消除双 switch 与跨阶段可变局部变量，确保后置 `--policy` 在 LoadPolicy 之前生效。
func parseInvocation(cfg *app.Config, sub string, rest []string) (cliInvocation, error) {
	switch sub {
	case "help", "-h", "--help":
		return cliInvocation{sub: "help", isHelp: true}, nil
	case "version", "--version", "-V":
		return cliInvocation{
			sub: "version",
			run: func(*app.Config, cliRuntime) (response.Envelope, string) { return versionEnv(), "" },
		}, nil
	case "install-skill":
		opt, err := parseInstallSkill(rest)
		if err != nil {
			return cliInvocation{}, err
		}
		return cliInvocation{
			sub: "install-skill",
			run: func(_ *app.Config, rt cliRuntime) (response.Envelope, string) {
				opt.Env = rt.setupEnv
				opt.Interactive = rt.stdinIsCharDev && !opt.Yes && !opt.DryRun && !opt.ListOnly
				opt.In = rt.stdin
				opt.ErrOut = rt.errOut
				return setup.RunInstallSkill(opt), ""
			},
		}, nil
	case "init":
		opt, err := parseInit(cfg, rest)
		if err != nil {
			return cliInvocation{}, err
		}
		return cliInvocation{
			sub: "init",
			run: func(c *app.Config, rt cliRuntime) (response.Envelope, string) {
				opt.Env = rt.setupEnv
				opt.Interactive = rt.stdinIsCharDev && !opt.Yes && !opt.DryRun
				opt.In = rt.stdin
				opt.ErrOut = rt.errOut
				return setup.RunInit(c, opt), ""
			},
		}, nil
	case "hosts":
		if err := parseNoPositionalArgs(cfg, sub, rest); err != nil {
			return cliInvocation{}, err
		}
		return cliInvocation{
			sub:         "hosts",
			needsPolicy: true,
			run:         func(c *app.Config, _ cliRuntime) (response.Envelope, string) { return app.Hosts(c), "hosts" },
		}, nil
	case "policy":
		if err := parseNoPositionalArgs(cfg, sub, rest); err != nil {
			return cliInvocation{}, err
		}
		return cliInvocation{
			sub:         "policy",
			needsPolicy: true,
			run:         func(c *app.Config, _ cliRuntime) (response.Envelope, string) { return app.ShowPolicy(c), "policy" },
		}, nil
	case "exec":
		spec, err := parseExec(cfg, rest)
		if err != nil {
			return cliInvocation{}, err
		}
		return cliInvocation{
			sub:         "exec",
			needsPolicy: true,
			run: func(c *app.Config, rt cliRuntime) (response.Envelope, string) {
				if spec.useStdin {
					cmd, err := readCommandFromStdin(rt.stdin, rt.stdinIsCharDev, c.Policy.MaxCommandChars)
					if err != nil {
						return usageEnv("exec", err.Error()), "exec --stdin"
					}
					return app.ExecCommand(c, spec.host, cmd), cmd
				}
				return app.Exec(c, spec.host, spec.cmdParts), strings.Join(spec.cmdParts, " ")
			},
		}, nil
	case "get":
		host, remote, local, err := parseGet(cfg, rest)
		if err != nil {
			return cliInvocation{}, err
		}
		auditCmd := "get " + remote
		if local != "" {
			auditCmd += " " + local
		}
		return cliInvocation{
			sub:         "get",
			needsPolicy: true,
			run:         func(c *app.Config, _ cliRuntime) (response.Envelope, string) { return app.Get(c, host, remote, local), auditCmd },
		}, nil
	case "put":
		host, local, remote, err := parsePut(cfg, rest)
		if err != nil {
			return cliInvocation{}, err
		}
		auditCmd := "put " + local + " " + remote
		return cliInvocation{
			sub:         "put",
			needsPolicy: true,
			run:         func(c *app.Config, _ cliRuntime) (response.Envelope, string) { return app.Put(c, host, local, remote), auditCmd },
		}, nil
	case "doctor":
		host, err := parseDoctor(cfg, rest)
		if err != nil {
			return cliInvocation{}, err
		}
		return cliInvocation{
			sub:         "doctor",
			needsPolicy: true,
			run:         func(c *app.Config, _ cliRuntime) (response.Envelope, string) { return app.Doctor(c, host), "doctor " + host },
		}, nil
	default:
		return cliInvocation{}, fmt.Errorf("unknown subcommand: %s", sub)
	}
}

func parseNoPositionalArgs(cfg *app.Config, sub string, rest []string) error {
	pos, err := parseSubFlags(cfg, rest)
	if err != nil {
		return err
	}
	if len(pos) > 0 {
		return fmt.Errorf("unexpected arguments for %s: %s", sub, strings.Join(pos, " "))
	}
	return nil
}

func isCharDevice(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// readCommandFromStdin 从 stdin 读取原样远端命令字符串（配合 heredoc `<<'EOF'` 消除本机 shell 引号转义）。
// 读取上限做有界截断以防超大输入撑爆内存，真实长度限制仍交由 policy.CheckExec 报 policy_denied。
func readCommandFromStdin(r io.Reader, isCharDev bool, maxChars int) (string, error) {
	if isCharDev {
		return "", fmt.Errorf("--stdin requires piped, file, or heredoc input")
	}
	if r == nil {
		return "", fmt.Errorf("command from stdin is empty")
	}
	if maxChars <= 0 {
		maxChars = policy.DefaultMaxCommandChars
	}
	// 预留少量余量覆盖末尾换行与超限判定，避免精确等于 maxChars 且带末尾换行时误判。
	const slack = 4096
	data, err := io.ReadAll(io.LimitReader(r, int64(maxChars)+slack+1))
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	if strings.IndexByte(string(data), 0) >= 0 {
		return "", fmt.Errorf("command from stdin must not contain NUL bytes")
	}
	// 将 Windows 管道/文件传入的 CRLF 统一归一化为 LF，避免中间行残留 \r 导致远端 POSIX shell 语法错。
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	cmd := strings.TrimRight(normalized, "\r\n")
	if strings.TrimSpace(cmd) == "" {
		return "", fmt.Errorf("command from stdin is empty")
	}
	return cmd, nil
}

func isMetaSub(sub string) bool {
	switch sub {
	case "version", "--version", "-V", "help", "-h", "--help":
		return true
	default:
		return false
	}
}

// versionEnv 构造 version 子命令的 JSON 信封（action=version，result 含 CLI 版本）。
func versionEnv() response.Envelope {
	return response.OK("version", response.MetaOptions{}, map[string]string{"version": version.Version})
}

func usageEnv(action, msg string) response.Envelope {
	return response.Fail(action, response.CodeUsage, msg, response.MetaOptions{}, nil)
}

func helpText() string {
	return `ssh-remote — thin OpenSSH wrapper for agent skills (S2)

Usage:
  ssh-remote init [init-flags] [flags]
  ssh-remote install-skill [skill-flags]
  ssh-remote hosts [flags]
  ssh-remote exec [flags] <host> [flags] -- <command...>
  ssh-remote exec [flags] <host> [flags] --stdin
  ssh-remote get  [flags] <host> <remote-path> [local-path]
  ssh-remote put  [flags] <host> <local-path> <remote-path>
  ssh-remote policy [flags]
  ssh-remote doctor [flags] <host>
  ssh-remote version

Global flags (accepted before or after subcommand; before -- for exec):
  --config <path>    ssh config file (-F)
  --policy <path>    policy.toml path
  --timeout <dur>    e.g. 30s, 2m
  --workdir <path>   remote cd before exec
  --stdin            exec only: read exact command from stdin (e.g. <<'EOF')

Init / install-skill flags:
  --list             install-skill: list built-in agent targets and detection status
  --target <ids>     comma-separated targets (agents,claude,pi,codex,gemini,antigravity,cursor,opencode,all)
  --dir <path>       custom skill directory (repeatable)
  --dry-run          preview planned changes without writing files or probing remote hosts
  --yes, -y          run non-interactively without confirmation prompts
  --policy-mode <m>  init only: keep | default | readonly
  --doctor <host>    init only: run doctor probe for the specified host
  --skip-skill       init only: skip agent skill installation step
  --skip-policy      init only: skip policy.toml step
  --skip-doctor      init only: skip doctor probe step
  --force            init only: allow overwriting existing policy.toml in non-interactive mode
`
}

// globalFlagSpec 是带值全局旗标的单一事实源：同时驱动参数消费与 `--` 后首参误放检测。
type globalFlagSpec struct {
	name  string
	apply func(cfg *app.Config, val string) error
}

var globalFlagSpecs = []globalFlagSpec{
	{name: "--config", apply: func(cfg *app.Config, val string) error { cfg.SSHConfig = val; return nil }},
	{name: "--policy", apply: func(cfg *app.Config, val string) error { cfg.PolicyPath = val; return nil }},
	{name: "--timeout", apply: func(cfg *app.Config, val string) error {
		d, err := parsePositiveDuration(val)
		if err != nil {
			return err
		}
		cfg.Timeout = d
		return nil
	}},
	{name: "--workdir", apply: func(cfg *app.Config, val string) error { cfg.Workdir = val; return nil }},
}

// consumeValueFlag 解析 `--name value` 与 `--name=value` 两种带值旗标形式，供全局与子命令解析器复用。
func consumeValueFlag(args []string, i int, name string, stopAtSep bool) (val string, next int, matched bool, err error) {
	a := args[i]
	if a == name {
		if i+1 >= len(args) || (stopAtSep && args[i+1] == "--") {
			return "", i, true, fmt.Errorf("missing value for %s", name)
		}
		return args[i+1], i + 2, true, nil
	}
	if strings.HasPrefix(a, name+"=") {
		return strings.TrimPrefix(a, name+"="), i + 1, true, nil
	}
	return "", i, false, nil
}

// consumeGlobalFlag 尝试解析 argv[i] 处的全局旗标（支持 --k v 与 --k=v）。
func consumeGlobalFlag(cfg *app.Config, argv []string, i int) (next int, matched bool, err error) {
	for _, spec := range globalFlagSpecs {
		val, n, ok, err := consumeValueFlag(argv, i, spec.name, true)
		if !ok {
			continue
		}
		if err != nil {
			return 0, true, err
		}
		if err := spec.apply(cfg, val); err != nil {
			return 0, true, err
		}
		return n, true, nil
	}
	return i, false, nil
}

func parsePositiveDuration(raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid --timeout: %w", err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid --timeout: must be positive")
	}
	return d, nil
}

// parseGlobal 解析子命令之前的全局 flag，返回剩余 args。
func parseGlobal(argv []string) (*app.Config, []string, error) {
	cfg := &app.Config{}
	i := 0
	for i < len(argv) {
		a := argv[i]
		if a == "--" {
			i++
			break
		}
		if !strings.HasPrefix(a, "-") {
			break
		}
		if next, ok, err := consumeGlobalFlag(cfg, argv, i); err != nil {
			return nil, nil, err
		} else if ok {
			i = next
			continue
		}
		switch a {
		case "-h", "--help":
			return cfg, []string{"help"}, nil
		case "-V", "--version":
			return cfg, []string{"version"}, nil
		default:
			return nil, nil, fmt.Errorf("unknown flag: %s", a)
		}
	}
	return cfg, argv[i:], nil
}

// parseSubFlags 在非 exec 子命令参数中提取任意位置的全局旗标，返回纯位置参数。
// 遇到 `--` 后停止旗标解析，其余一律作为位置参数保留。
func parseSubFlags(cfg *app.Config, args []string) ([]string, error) {
	var pos []string
	for i := 0; i < len(args); {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if next, ok, err := consumeGlobalFlag(cfg, args, i); err != nil {
			return nil, err
		} else if ok {
			i = next
			continue
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			return nil, fmt.Errorf("unknown flag: %s", a)
		}
		pos = append(pos, a)
		i++
	}
	return pos, nil
}

// matchExecFlag 从 globalFlagSpecs 与 `--stdin` 派生，报告 a 是否为本 CLI 在 exec 上认识的旗标名。
func matchExecFlag(a string) string {
	if a == "--stdin" {
		return "--stdin"
	}
	for _, spec := range globalFlagSpecs {
		if a == spec.name || strings.HasPrefix(a, spec.name+"=") {
			return spec.name
		}
	}
	return ""
}

// detectMisplacedFlagAfterSep 检测 `--` 之后远端命令“首参”是否误放了本 CLI 旗标。
// 远端命令内部合法出现同名旗标（如 `docker run --timeout 30`）位于后续参数，不受影响。
func detectMisplacedFlagAfterSep(rest []string) error {
	if len(rest) == 0 {
		return nil
	}
	name := matchExecFlag(rest[0])
	if name == "" {
		return nil
	}
	if name == "--stdin" {
		return fmt.Errorf("flag --stdin must be placed before --, e.g. `ssh-remote exec <host> --stdin`")
	}
	return fmt.Errorf(
		"flag %s must be placed before --, e.g. "+
			"`ssh-remote exec <host> %s <value> -- <command...>`",
		name, name)
}

// parseExec 以单循环解析 exec 子命令：支持在 host 前后（-- 之前）放置全局旗标与 --stdin，
// 并将 -- 之后（或首个非旗标命令词之后）的参数原样保留给远端 shell。
func parseExec(cfg *app.Config, args []string) (execSpec, error) {
	var spec execSpec
	i := 0
	sawSep := false
	for i < len(args) {
		a := args[i]
		if a == "--" {
			if spec.host == "" {
				break
			}
			sawSep = true
			i++
			break
		}
		if a == "--stdin" {
			spec.useStdin = true
			i++
			continue
		}
		if next, ok, err := consumeGlobalFlag(cfg, args, i); err != nil {
			return spec, err
		} else if ok {
			i = next
			continue
		}
		if strings.HasPrefix(a, "-") {
			if spec.host == "" {
				return spec, fmt.Errorf("unknown flag for exec: %s", a)
			}
			return spec, fmt.Errorf("unknown flag for exec: %s (use -- before remote commands starting with -)", a)
		}
		if spec.host == "" {
			spec.host = a
			i++
			continue
		}
		break
	}
	if spec.host == "" {
		return spec, fmt.Errorf("usage: exec [flags] <host> [flags] (--stdin | -- <command...>)")
	}

	rest := args[i:]
	if spec.useStdin {
		if len(rest) > 0 {
			return spec, fmt.Errorf("--stdin cannot be combined with command arguments")
		}
		return spec, nil
	}
	if len(rest) == 0 {
		return spec, fmt.Errorf("command is required (pass -- <command...> or --stdin)")
	}
	if sawSep {
		if err := detectMisplacedFlagAfterSep(rest); err != nil {
			return spec, err
		}
	}
	spec.cmdParts = rest
	return spec, nil
}

func parseGet(cfg *app.Config, args []string) (host, remote, local string, err error) {
	pos, err := parseSubFlags(cfg, args)
	if err != nil {
		return "", "", "", err
	}
	if len(pos) < 2 || len(pos) > 3 {
		return "", "", "", fmt.Errorf("usage: get [flags] <host> <remote-path> [local-path]")
	}
	host, remote = pos[0], pos[1]
	if len(pos) == 3 {
		local = pos[2]
	}
	return host, remote, local, nil
}

func parsePut(cfg *app.Config, args []string) (host, local, remote string, err error) {
	pos, err := parseSubFlags(cfg, args)
	if err != nil {
		return "", "", "", err
	}
	if len(pos) != 3 {
		return "", "", "", fmt.Errorf("usage: put [flags] <host> <local-path> <remote-path>")
	}
	return pos[0], pos[1], pos[2], nil
}

func parseDoctor(cfg *app.Config, args []string) (host string, err error) {
	pos, err := parseSubFlags(cfg, args)
	if err != nil {
		return "", err
	}
	if len(pos) != 1 {
		return "", fmt.Errorf("usage: doctor [flags] <host>")
	}
	return pos[0], nil
}

// consumeSetupCommonFlag 解析 init 与 install-skill 共用的旗标（--dry-run / --yes / -y / --target / --dir）。
func consumeSetupCommonFlag(args []string, i int, dryRun, yes *bool, targets, customDirs *[]string) (next int, matched bool, err error) {
	switch args[i] {
	case "--dry-run":
		*dryRun = true
		return i + 1, true, nil
	case "--yes", "-y":
		*yes = true
		return i + 1, true, nil
	}
	if val, n, ok, err := consumeValueFlag(args, i, "--target", false); ok {
		if err != nil {
			return 0, true, err
		}
		*targets = append(*targets, val)
		return n, true, nil
	}
	if val, n, ok, err := consumeValueFlag(args, i, "--dir", false); ok {
		if err != nil {
			return 0, true, err
		}
		*customDirs = append(*customDirs, val)
		return n, true, nil
	}
	return i, false, nil
}

func parseInstallSkill(args []string) (setup.InstallSkillOptions, error) {
	var opt setup.InstallSkillOptions
	for i := 0; i < len(args); {
		if args[i] == "--list" {
			opt.ListOnly = true
			i++
			continue
		}
		if next, ok, err := consumeSetupCommonFlag(args, i, &opt.DryRun, &opt.Yes, &opt.Targets, &opt.CustomDirs); err != nil {
			return opt, err
		} else if ok {
			i = next
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			return opt, fmt.Errorf("unknown flag for install-skill: %s", args[i])
		}
		return opt, fmt.Errorf("unexpected argument for install-skill: %s", args[i])
	}
	return opt, nil
}

func parseInit(cfg *app.Config, args []string) (setup.InitOptions, error) {
	var opt setup.InitOptions
	for i := 0; i < len(args); {
		if next, ok, err := consumeGlobalFlag(cfg, args, i); err != nil {
			return opt, err
		} else if ok {
			i = next
			continue
		}
		if next, ok, err := consumeSetupCommonFlag(args, i, &opt.DryRun, &opt.Yes, &opt.Targets, &opt.CustomDirs); err != nil {
			return opt, err
		} else if ok {
			i = next
			continue
		}
		switch args[i] {
		case "--force":
			opt.Force = true
			i++
			continue
		case "--skip-skill":
			opt.SkipSkill = true
			i++
			continue
		case "--skip-policy":
			opt.SkipPolicy = true
			i++
			continue
		case "--skip-doctor":
			opt.SkipDoctor = true
			i++
			continue
		}
		if val, next, ok, err := consumeValueFlag(args, i, "--policy-mode", false); ok {
			if err != nil {
				return opt, err
			}
			opt.PolicyMode = val
			i = next
			continue
		}
		if val, next, ok, err := consumeValueFlag(args, i, "--doctor", false); ok {
			if err != nil {
				return opt, err
			}
			opt.DoctorHost = val
			i = next
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			return opt, fmt.Errorf("unknown flag for init: %s", args[i])
		}
		return opt, fmt.Errorf("unexpected argument for init: %s", args[i])
	}
	return opt, nil
}
