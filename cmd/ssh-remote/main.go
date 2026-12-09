// ssh-remote：Skill 友好的 OpenSSH 薄封装 CLI（Spec S2）。
package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/CodingOX/ssh-remote/internal/app"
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

func main() {
	cfg, args, err := parseGlobal(os.Args[1:])
	if err != nil {
		writeUsage(err.Error())
		return
	}
	if len(args) == 0 {
		writeUsage("subcommand required: init | install-skill | hosts | exec | get | put | policy | doctor")
		return
	}

	// version / help 不依赖 policy，避免坏 policy.toml 挡住排障入口
	if isMetaSub(args[0]) {
		writeMeta(args[0])
		return
	}

	env := executeCLI(cfg, args[0], args[1:], os.Stdin, isCharDevice(os.Stdin))
	response.WriteAndExit(env)
}

// executeCLI 先解析子命令及子命令位置上的旗标，再加载 policy 并分派执行。
// 这样放在子命令之后的 `--policy` / `--config` / `--timeout` / `--workdir` 也能生效。
func executeCLI(cfg *app.Config, sub string, rest []string, stdin io.Reader, stdinIsCharDev bool) response.Envelope {
	return executeCLIWithIO(cfg, sub, rest, stdin, stdinIsCharDev, os.Stderr, setup.DefaultEnv())
}

// executeCLIWithIO 允许测试注入 stderr 缓冲与隔离路径环境，避免污染真实 $HOME。
func executeCLIWithIO(cfg *app.Config, sub string, rest []string, stdin io.Reader, stdinIsCharDev bool, errOut io.Writer, env setup.Env) response.Envelope {
	// init / install-skill 不强制预加载 policy.toml，避免首次使用或坏配置阻断初始化与排障。
	switch sub {
	case "install-skill":
		opt, err := parseInstallSkill(rest)
		if err != nil {
			return usageEnv("install-skill", err.Error())
		}
		opt.Env = env
		opt.Interactive = stdinIsCharDev && !opt.Yes && !opt.DryRun && !opt.ListOnly
		opt.In = stdin
		opt.ErrOut = errOut
		return setup.RunInstallSkill(opt)
	case "init":
		opt, err := parseInit(cfg, rest)
		if err != nil {
			return usageEnv("init", err.Error())
		}
		opt.Env = env
		opt.Interactive = stdinIsCharDev && !opt.Yes && !opt.DryRun
		opt.In = stdin
		opt.ErrOut = errOut
		return setup.RunInit(cfg, opt)
	}

	var (
		execArg    execSpec
		getHost    string
		getRemote  string
		getLocal   string
		putHost    string
		putLocal   string
		putRemote  string
		doctorHost string
		err        error
	)

	switch sub {
	case "hosts", "policy":
		var pos []string
		pos, err = parseSubFlags(cfg, rest)
		if err == nil && len(pos) > 0 {
			err = fmt.Errorf("unexpected arguments for %s: %s", sub, strings.Join(pos, " "))
		}
	case "exec":
		execArg, err = parseExec(cfg, rest)
	case "get":
		getHost, getRemote, getLocal, err = parseGet(cfg, rest)
	case "put":
		putHost, putLocal, putRemote, err = parsePut(cfg, rest)
	case "doctor":
		doctorHost, err = parseDoctor(cfg, rest)
	default:
		return usageEnv(sub, "unknown subcommand: "+sub)
	}
	if err != nil {
		return usageEnv(sub, err.Error())
	}

	if err := cfg.LoadPolicy(); err != nil {
		return response.Envelope{
			OK:        false,
			Action:    sub,
			Retriable: response.RetriableFor(response.CodeUsage, false),
			Error:     &response.ErrorBody{Code: response.CodeUsage, Message: "policy: " + err.Error()},
			Meta: response.Meta{
				Version:   version.Version,
				Host:      nil,
				TimeoutMs: 0,
			},
			Result: nil,
		}
	}

	switch sub {
	case "hosts":
		return app.Hosts(cfg)
	case "exec":
		if execArg.useStdin {
			cmd, err := readCommandFromStdin(stdin, stdinIsCharDev, cfg.Policy.MaxCommandChars)
			if err != nil {
				return usageEnv("exec", err.Error())
			}
			return app.ExecCommand(cfg, execArg.host, cmd)
		}
		return app.Exec(cfg, execArg.host, execArg.cmdParts)
	case "get":
		return app.Get(cfg, getHost, getRemote, getLocal)
	case "put":
		return app.Put(cfg, putHost, putLocal, putRemote)
	case "policy":
		return app.ShowPolicy(cfg)
	case "doctor":
		return app.Doctor(cfg, doctorHost)
	default:
		return usageEnv(sub, "unknown subcommand: "+sub)
	}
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

func writeMeta(sub string) {
	switch sub {
	case "help", "-h", "--help":
		fmt.Fprint(os.Stderr, helpText())
		os.Exit(0)
	default:
		response.WriteAndExit(versionEnv())
	}
}

// versionEnv 构造 version 子命令的 JSON 信封（action=version，result 含 CLI 版本）。
func versionEnv() response.Envelope {
	return response.Envelope{
		OK:        true,
		Action:    "version",
		Retriable: response.RetriableFor("", true),
		Error:     nil,
		Meta: response.Meta{
			Version:   version.Version,
			Host:      nil,
			TimeoutMs: 0,
		},
		Result: response.MustResult(map[string]string{"version": version.Version}),
	}
}

func usageEnv(action, msg string) response.Envelope {
	code := response.CodeUsage
	return response.Envelope{
		OK:        false,
		Action:    action,
		Retriable: response.RetriableFor(code, false),
		Error:     &response.ErrorBody{Code: code, Message: msg},
		Meta: response.Meta{
			Version:   version.Version,
			Host:      nil,
			TimeoutMs: 0,
		},
		Result: nil,
	}
}

func writeUsage(msg string) {
	response.WriteAndExit(usageEnv("usage", msg))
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

// consumeGlobalFlag 尝试解析 argv[i] 处的全局旗标（支持 --k v 与 --k=v）。
// 返回值 next 为消费后的下一索引，matched 表示是否命中已知全局旗标。
func consumeGlobalFlag(cfg *app.Config, argv []string, i int) (next int, matched bool, err error) {
	a := argv[i]
	takeValue := func(name string) (string, int, error) {
		if i+1 >= len(argv) || argv[i+1] == "--" {
			return "", i, fmt.Errorf("missing value for %s", name)
		}
		return argv[i+1], i + 2, nil
	}

	switch {
	case a == "--config":
		v, n, err := takeValue("--config")
		if err != nil {
			return 0, true, err
		}
		cfg.SSHConfig = v
		return n, true, nil
	case strings.HasPrefix(a, "--config="):
		cfg.SSHConfig = strings.TrimPrefix(a, "--config=")
		return i + 1, true, nil
	case a == "--policy":
		v, n, err := takeValue("--policy")
		if err != nil {
			return 0, true, err
		}
		cfg.PolicyPath = v
		return n, true, nil
	case strings.HasPrefix(a, "--policy="):
		cfg.PolicyPath = strings.TrimPrefix(a, "--policy=")
		return i + 1, true, nil
	case a == "--timeout":
		v, n, err := takeValue("--timeout")
		if err != nil {
			return 0, true, err
		}
		d, err := parsePositiveDuration(v)
		if err != nil {
			return 0, true, err
		}
		cfg.Timeout = d
		return n, true, nil
	case strings.HasPrefix(a, "--timeout="):
		d, err := parsePositiveDuration(strings.TrimPrefix(a, "--timeout="))
		if err != nil {
			return 0, true, err
		}
		cfg.Timeout = d
		return i + 1, true, nil
	case a == "--workdir":
		v, n, err := takeValue("--workdir")
		if err != nil {
			return 0, true, err
		}
		cfg.Workdir = v
		return n, true, nil
	case strings.HasPrefix(a, "--workdir="):
		cfg.Workdir = strings.TrimPrefix(a, "--workdir=")
		return i + 1, true, nil
	default:
		return i, false, nil
	}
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

// execFlagNames 是仅用于 `--` 之后首参误放检测的 CLI 旗标名。
var execFlagNames = []string{"--config", "--policy", "--timeout", "--workdir", "--stdin"}

// matchExecFlag 报告 a 是否为本 CLI 在 exec 上认识的旗标名。
func matchExecFlag(a string) string {
	for _, name := range execFlagNames {
		if a == name || (name != "--stdin" && strings.HasPrefix(a, name+"=")) {
			return name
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

// parseExec 解析 exec 子命令：支持在 host 前后（-- 之前）放置全局旗标与 --stdin，
// 并将 -- 之后（或首个非旗标命令词之后）的参数原样保留给远端 shell。
func parseExec(cfg *app.Config, args []string) (execSpec, error) {
	var spec execSpec
	i := 0
	// 1) host 之前允许出现全局旗标或 --stdin（如 `exec --workdir /tmp h -- pwd`）
	for i < len(args) {
		a := args[i]
		if a == "--" {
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
			return spec, fmt.Errorf("unknown flag for exec: %s", a)
		}
		spec.host = a
		i++
		break
	}
	if spec.host == "" {
		return spec, fmt.Errorf("usage: exec [flags] <host> [flags] (--stdin | -- <command...>)")
	}

	// 2) host 之后、--（或首个命令词）之前同样允许出现全局旗标或 --stdin
	//    （如 `exec prod-api --workdir /var/log/nginx -- tail -n 50 error.log`）
	sawSep := false
	for i < len(args) {
		a := args[i]
		if a == "--" {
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
			return spec, fmt.Errorf("unknown flag for exec: %s (use -- before remote commands starting with -)", a)
		}
		break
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
	// 3) 若在 `--` 之后首参仍误放本 CLI 旗标，提前返回 usage 错误。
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

func parseInstallSkill(args []string) (setup.InstallSkillOptions, error) {
	var opt setup.InstallSkillOptions
	takeVal := func(name string, i int) (string, int, error) {
		if i+1 >= len(args) {
			return "", i, fmt.Errorf("missing value for %s", name)
		}
		return args[i+1], i + 2, nil
	}
	for i := 0; i < len(args); {
		a := args[i]
		switch {
		case a == "--list":
			opt.ListOnly = true
			i++
		case a == "--dry-run":
			opt.DryRun = true
			i++
		case a == "--yes" || a == "-y":
			opt.Yes = true
			i++
		case a == "--target":
			v, next, err := takeVal("--target", i)
			if err != nil {
				return opt, err
			}
			opt.Targets = append(opt.Targets, v)
			i = next
		case strings.HasPrefix(a, "--target="):
			opt.Targets = append(opt.Targets, strings.TrimPrefix(a, "--target="))
			i++
		case a == "--dir":
			v, next, err := takeVal("--dir", i)
			if err != nil {
				return opt, err
			}
			opt.CustomDirs = append(opt.CustomDirs, v)
			i = next
		case strings.HasPrefix(a, "--dir="):
			opt.CustomDirs = append(opt.CustomDirs, strings.TrimPrefix(a, "--dir="))
			i++
		case strings.HasPrefix(a, "-"):
			return opt, fmt.Errorf("unknown flag for install-skill: %s", a)
		default:
			return opt, fmt.Errorf("unexpected argument for install-skill: %s", a)
		}
	}
	return opt, nil
}

func parseInit(cfg *app.Config, args []string) (setup.InitOptions, error) {
	var opt setup.InitOptions
	takeVal := func(name string, i int) (string, int, error) {
		if i+1 >= len(args) {
			return "", i, fmt.Errorf("missing value for %s", name)
		}
		return args[i+1], i + 2, nil
	}
	for i := 0; i < len(args); {
		a := args[i]
		if next, ok, err := consumeGlobalFlag(cfg, args, i); err != nil {
			return opt, err
		} else if ok {
			i = next
			continue
		}
		switch {
		case a == "--dry-run":
			opt.DryRun = true
			i++
		case a == "--yes" || a == "-y":
			opt.Yes = true
			i++
		case a == "--force":
			opt.Force = true
			i++
		case a == "--skip-skill":
			opt.SkipSkill = true
			i++
		case a == "--skip-policy":
			opt.SkipPolicy = true
			i++
		case a == "--skip-doctor":
			opt.SkipDoctor = true
			i++
		case a == "--target":
			v, next, err := takeVal("--target", i)
			if err != nil {
				return opt, err
			}
			opt.Targets = append(opt.Targets, v)
			i = next
		case strings.HasPrefix(a, "--target="):
			opt.Targets = append(opt.Targets, strings.TrimPrefix(a, "--target="))
			i++
		case a == "--dir":
			v, next, err := takeVal("--dir", i)
			if err != nil {
				return opt, err
			}
			opt.CustomDirs = append(opt.CustomDirs, v)
			i = next
		case strings.HasPrefix(a, "--dir="):
			opt.CustomDirs = append(opt.CustomDirs, strings.TrimPrefix(a, "--dir="))
			i++
		case a == "--policy-mode":
			v, next, err := takeVal("--policy-mode", i)
			if err != nil {
				return opt, err
			}
			opt.PolicyMode = v
			i = next
		case strings.HasPrefix(a, "--policy-mode="):
			opt.PolicyMode = strings.TrimPrefix(a, "--policy-mode=")
			i++
		case a == "--doctor":
			v, next, err := takeVal("--doctor", i)
			if err != nil {
				return opt, err
			}
			opt.DoctorHost = v
			i = next
		case strings.HasPrefix(a, "--doctor="):
			opt.DoctorHost = strings.TrimPrefix(a, "--doctor=")
			i++
		case strings.HasPrefix(a, "-"):
			return opt, fmt.Errorf("unknown flag for init: %s", a)
		default:
			return opt, fmt.Errorf("unexpected argument for init: %s", a)
		}
	}
	return opt, nil
}
