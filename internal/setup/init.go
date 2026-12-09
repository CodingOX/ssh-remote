package setup

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/CodingOX/ssh-remote/config"
	"github.com/CodingOX/ssh-remote/internal/app"
	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/runner"
	"github.com/CodingOX/ssh-remote/internal/sshconfig"
	"github.com/CodingOX/ssh-remote/internal/version"
)

// InstallSkillOptions 控制 install-skill 子命令的行为。
type InstallSkillOptions struct {
	Env         Env
	ListOnly    bool
	Targets     []string
	CustomDirs  []string
	DryRun      bool
	Yes         bool
	Interactive bool
	In          io.Reader
	ErrOut      io.Writer
}

// InitOptions 控制 init 四步引导式初始化向导的行为。
type InitOptions struct {
	Env         Env
	Targets     []string
	CustomDirs  []string
	SkipSkill   bool
	PolicyMode  string // "" | "keep" | "default" | "readonly"
	SkipPolicy  bool
	DoctorHost  string
	SkipDoctor  bool
	Force       bool
	DryRun      bool
	Yes         bool
	Interactive bool
	In          io.Reader
	ErrOut      io.Writer
}

// Prompter 将交互引导输出严格隔离到 stderr，不污染 stdout 的单 JSON 合同。
type Prompter struct {
	r *bufio.Reader
	w io.Writer
}

func newPrompter(in io.Reader, errOut io.Writer) *Prompter {
	if errOut == nil {
		errOut = io.Discard
	}
	var br *bufio.Reader
	if in != nil {
		br = bufio.NewReader(in)
	}
	return &Prompter{r: br, w: errOut}
}

func (p *Prompter) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(p.w, format, args...)
}

func (p *Prompter) readLine(prompt string) (string, error) {
	p.printf("%s", prompt)
	if p.r == nil {
		return "", io.EOF
	}
	line, err := p.r.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	trimmed := strings.TrimSpace(line)
	if err == io.EOF && trimmed == "" {
		return "", io.EOF
	}
	return trimmed, nil
}

func (p *Prompter) confirm(prompt string, defaultYes bool) (bool, error) {
	suffix := " [y/N]: "
	if defaultYes {
		suffix = " [Y/n]: "
	}
	line, err := p.readLine(prompt + suffix)
	if err != nil {
		if err == io.EOF {
			return defaultYes, nil
		}
		return false, err
	}
	if line == "" {
		return defaultYes, nil
	}
	switch strings.ToLower(line) {
	case "y", "yes", "是", "确认":
		return true, nil
	case "n", "no", "否":
		return false, nil
	default:
		return defaultYes, nil
	}
}

func setupFail(action, host, code, msg string) response.Envelope {
	return response.Envelope{
		OK:        false,
		Action:    action,
		Retriable: response.RetriableFor(code, false),
		Error:     &response.ErrorBody{Code: code, Message: msg},
		Meta: response.Meta{
			Version:   version.Version,
			Host:      response.HostPtr(host),
			TimeoutMs: 0,
		},
		Result: nil,
	}
}

func setupOK(action, host string, result any) response.Envelope {
	return response.Envelope{
		OK:        true,
		Action:    action,
		Retriable: response.RetriableFor("", true),
		Error:     nil,
		Meta: response.Meta{
			Version:   version.Version,
			Host:      response.HostPtr(host),
			TimeoutMs: 0,
		},
		Result: response.MustResult(result),
	}
}

// RunInstallSkill 执行 install-skill 子命令（支持 --list、交互引导、--dry-run 与 --yes）。
func RunInstallSkill(opt InstallSkillOptions) response.Envelope {
	bundle, err := LoadBundle()
	if err != nil {
		return setupFail("install-skill", "", response.CodeInternal, err.Error())
	}
	allTargets := DetectTargets(opt.Env, bundle)

	if opt.ListOnly {
		return setupOK("install-skill", "", map[string]any{
			"bundle_version": version.Version,
			"bundled_files":  BundledFilePaths(bundle),
			"targets":        allTargets,
		})
	}

	if !opt.Interactive && !opt.Yes && !opt.DryRun {
		return setupFail("install-skill", "", response.CodeUsage,
			"interactive mode requires a TTY; pass --list to inspect targets, --dry-run to preview, or --yes to install")
	}

	p := newPrompter(opt.In, opt.ErrOut)
	if opt.Interactive {
		p.printf("\n=== ssh-remote Skill 安装向导 (%s) ===\n", version.Version)
	}

	selected, skipped, err := resolveSkillSelection(p, opt.Env, allTargets, opt.Targets, opt.CustomDirs, bundle, opt.Interactive, false)
	if err != nil {
		return setupFail("install-skill", "", response.CodeUsage, err.Error())
	}
	if skipped {
		return setupOK("install-skill", "", map[string]any{
			"dry_run":        opt.DryRun,
			"bundle_version": version.Version,
			"bundled_files":  BundledFilePaths(bundle),
			"targets":        []TargetResult{},
			"skipped":        true,
		})
	}
	if len(selected) == 0 && !opt.DryRun {
		return setupFail("install-skill", "", response.CodeUsage,
			"no agent skill directories auto-detected; pass --target <id> (e.g. agents, claude, codex, antigravity) or --dir <path>")
	}

	results, err := executeSkillPlan(p, selected, bundle, opt.Env, opt.DryRun, opt.Interactive)
	if err != nil {
		return setupFail("install-skill", "", response.CodeLocalFS, err.Error())
	}
	if opt.Interactive {
		p.printf("\n已完成 Skill 同步，结构化结果已输出到 stdout。\n")
	}
	return setupOK("install-skill", "", map[string]any{
		"dry_run":        opt.DryRun,
		"bundle_version": version.Version,
		"bundled_files":  BundledFilePaths(bundle),
		"targets":        results,
	})
}

// RunInit 执行四步引导式初始化向导：OpenSSH 检查 → Skill 安装 → policy.toml → SSH Host / doctor 验证。
func RunInit(cfg *app.Config, opt InitOptions) response.Envelope {
	if cfg == nil {
		cfg = &app.Config{}
	}
	if !opt.Interactive && !opt.Yes && !opt.DryRun {
		return setupFail("init", "", response.CodeUsage,
			"interactive mode requires a TTY; pass --dry-run to preview or --yes to run non-interactively")
	}

	policyMode := strings.ToLower(strings.TrimSpace(opt.PolicyMode))
	switch policyMode {
	case "", "keep", "default", "readonly":
	default:
		return setupFail("init", "", response.CodeUsage,
			fmt.Sprintf("invalid --policy-mode %q (supported: keep, default, readonly)", opt.PolicyMode))
	}

	bundle, err := LoadBundle()
	if err != nil {
		return setupFail("init", "", response.CodeInternal, err.Error())
	}
	allTargets := DetectTargets(opt.Env, bundle)
	p := newPrompter(opt.In, opt.ErrOut)

	if opt.Interactive {
		p.printf("\n=== ssh-remote 引导式初始化向导 (%s) ===\n", version.Version)
	}

	// ── Step 1/4: 本机 OpenSSH 环境检查 ──────────────────────────────────────
	envStatus := probeLocalEnv(cfg)
	envSection := map[string]any{
		"os":          osName(opt.Env),
		"ssh_binary":  envStatus.SSHBinary,
		"scp_binary":  envStatus.SCPBinary,
		"mux_enabled": envStatus.MuxEnabled,
	}
	if opt.Interactive {
		p.printf("\n[1/4] 本机 OpenSSH 环境检查\n")
		p.printf("  - ssh: %s\n", boolMark(envStatus.SSHBinary, "已就绪", "未找到（请安装系统 OpenSSH 客户端）"))
		p.printf("  - scp: %s\n", boolMark(envStatus.SCPBinary, "已就绪", "未找到（请安装系统 OpenSSH 客户端）"))
		if envStatus.MuxEnabled {
			p.printf("  - ControlMaster 握手复用: 已支持\n")
		} else if opt.Env.isWindows() {
			p.printf("  - ControlMaster 握手复用: 原生 Windows 自动关闭（推荐在 WSL 中使用完整能力）\n")
		} else {
			p.printf("  - ControlMaster 握手复用: 未启用\n")
		}
	}

	// ── Step 2/4: 安装 / 同步 Agent Skill ────────────────────────────────────
	var skillSection map[string]any
	if opt.SkipSkill {
		skillSection = map[string]any{
			"skipped":        true,
			"bundle_version": version.Version,
			"bundled_files":  BundledFilePaths(bundle),
			"targets":        []TargetResult{},
		}
		if opt.Interactive {
			p.printf("\n[2/4] Agent Skill 安装（已通过 --skip-skill 跳过）\n")
		}
	} else {
		if opt.Interactive {
			p.printf("\n[2/4] 安装 / 同步 Agent Skill\n")
		}
		selected, skipped, selErr := resolveSkillSelection(p, opt.Env, allTargets, opt.Targets, opt.CustomDirs, bundle, opt.Interactive, true)
		if selErr != nil {
			return setupFail("init", "", response.CodeUsage, selErr.Error())
		}
		if skipped || len(selected) == 0 {
			skillSection = map[string]any{
				"skipped":        true,
				"bundle_version": version.Version,
				"bundled_files":  BundledFilePaths(bundle),
				"targets":        []TargetResult{},
			}
			if opt.Interactive && len(selected) == 0 && !skipped {
				p.printf("  未选择任何目标，跳过 Skill 安装。\n")
			}
		} else {
			results, applyErr := executeSkillPlan(p, selected, bundle, opt.Env, opt.DryRun, opt.Interactive)
			if applyErr != nil {
				return setupFail("init", "", response.CodeLocalFS, applyErr.Error())
			}
			skillSection = map[string]any{
				"skipped":        false,
				"bundle_version": version.Version,
				"bundled_files":  BundledFilePaths(bundle),
				"targets":        results,
			}
		}
	}

	// ── Step 3/4: 初始化 policy.toml ─────────────────────────────────────────
	policyPath := cfg.PolicyPath
	if policyPath == "" {
		policyPath = defaultPolicyPathForEnv(opt.Env)
	}
	policySection, err := runPolicyStep(p, policyPath, policyMode, opt.SkipPolicy, opt.Force, opt.DryRun, opt.Interactive)
	if err != nil {
		return setupFail("init", "", response.CodeLocalFS, err.Error())
	}

	// ── Step 4/4: 扫描 SSH Host 并可选运行 doctor ─────────────────────────────
	sshConfigPath := cfg.SSHConfig
	if sshConfigPath == "" {
		sshConfigPath = defaultSSHConfigPathForEnv(opt.Env)
	}
	sshSection, doctorHost, err := runSSHDoctorStep(p, cfg, sshConfigPath, policyPath, envStatus.SSHBinary, opt.DoctorHost, opt.SkipDoctor, opt.DryRun, opt.Interactive)
	if err != nil {
		return setupFail("init", doctorHost, response.CodeInternal, err.Error())
	}

	if opt.Interactive {
		p.printf("\n初始化完成！常用验证命令：\n")
		p.printf("  ssh-remote hosts\n")
		p.printf("  ssh-remote doctor <host>\n")
		p.printf("  ssh-remote policy\n\n")
	}

	return setupOK("init", doctorHost, map[string]any{
		"dry_run":     opt.DryRun,
		"environment": envSection,
		"skill":       skillSection,
		"policy":      policySection,
		"ssh":         sshSection,
	})
}

func resolveSkillSelection(
	p *Prompter,
	env Env,
	allTargets []Target,
	targetIDs []string,
	customDirs []string,
	bundle []BundleFile,
	interactive bool,
	allowSkip bool,
) ([]Target, bool, error) {
	if len(targetIDs) > 0 || len(customDirs) > 0 {
		selected, err := SelectTargets(env, allTargets, targetIDs, customDirs, bundle)
		return selected, false, err
	}
	if !interactive {
		return DefaultDetectedTargets(allTargets), false, nil
	}

	// 交互式展示所有支持目标与本机探测状态
	defaultIdx := make([]int, 0, len(allTargets))
	p.printf("  支持安装到以下 Agent Skill 目录（内嵌 %d 个文件，按文件增量同步，不删除自定义文件）：\n", len(bundle))
	for i, t := range allTargets {
		badge := targetStatusBadge(t)
		p.printf("    [%d] %-26s %-12s %s\n", i+1, t.Label, badge, t.Path)
		if t.Detected {
			defaultIdx = append(defaultIdx, i+1)
		}
	}
	if len(defaultIdx) == 0 && len(allTargets) > 0 {
		// 本机未探测到任何用户级 Agent 时，默认推荐通用项目级 .agents/skills
		defaultIdx = []int{1}
	}

	defStr := joinInts(defaultIdx)
	hint := fmt.Sprintf("  请选择目标编号（逗号分隔，all=全部，输入路径=自定义目录，skip=跳过；回车默认 [%s]）: ", defStr)
	if !allowSkip {
		hint = fmt.Sprintf("  请选择目标编号（逗号分隔，all=全部，输入路径=自定义目录，0=取消；回车默认 [%s]）: ", defStr)
	}
	line, err := p.readLine(hint)
	if err != nil {
		if err == io.EOF {
			line = ""
		} else {
			return nil, false, err
		}
	}

	if line == "" {
		selected := make([]Target, 0, len(defaultIdx))
		for _, idx := range defaultIdx {
			selected = append(selected, allTargets[idx-1])
		}
		return selected, false, nil
	}

	lower := strings.ToLower(strings.TrimSpace(line))
	if lower == "0" || lower == "skip" || lower == "none" || lower == "n" {
		return nil, true, nil
	}
	if lower == "all" {
		return allTargets, false, nil
	}

	var chosenIDs []string
	var chosenDirs []string
	for _, token := range strings.Split(line, ",") {
		tok := strings.TrimSpace(token)
		if tok == "" {
			continue
		}
		if num, err := strconv.Atoi(tok); err == nil {
			if num < 1 || num > len(allTargets) {
				return nil, false, fmt.Errorf("invalid target index %d (expected 1-%d)", num, len(allTargets))
			}
			chosenIDs = append(chosenIDs, allTargets[num-1].ID)
			continue
		}
		// 若像路径（含 /、\ 或以 ~ / . 开头）则作为自定义目录，否则按 target ID 解析
		if strings.ContainsAny(tok, `/\`) || strings.HasPrefix(tok, "~") || strings.HasPrefix(tok, ".") {
			chosenDirs = append(chosenDirs, tok)
		} else {
			chosenIDs = append(chosenIDs, tok)
		}
	}

	selected, err := SelectTargets(env, allTargets, chosenIDs, chosenDirs, bundle)
	return selected, false, err
}

func executeSkillPlan(p *Prompter, selected []Target, bundle []BundleFile, env Env, dryRun, interactive bool) ([]TargetResult, error) {
	planned := make([]TargetResult, 0, len(selected))
	needWrite := false
	for _, t := range selected {
		res, err := PlanTarget(t, bundle)
		if err != nil {
			return nil, err
		}
		for _, fp := range res.Files {
			if fp.Action != "unchanged" {
				needWrite = true
				break
			}
		}
		planned = append(planned, res)
	}

	if interactive {
		p.printf("  文件变更预览：\n")
		for _, tr := range planned {
			p.printf("    -> %s (%s)\n", tr.Path, tr.Label)
			for _, fp := range tr.Files {
				mark := "="
				switch fp.Action {
				case "create":
					mark = "+"
				case "update":
					mark = "~"
				}
				p.printf("       %s %s (%s)\n", mark, fp.Path, fp.Action)
			}
		}
		if !dryRun && needWrite {
			ok, err := p.confirm("  确认写入/更新上述 Skill 文件？", true)
			if err != nil {
				return nil, err
			}
			if !ok {
				for i := range planned {
					planned[i].Status = "skipped"
				}
				return planned, nil
			}
		}
	}

	results := make([]TargetResult, 0, len(selected))
	for _, t := range selected {
		res, err := ApplyTarget(t, bundle, env, dryRun)
		if err != nil {
			return nil, err
		}
		results = append(results, res)
	}
	return results, nil
}

// RenderPolicyTemplate 根据模式生成经过严格校验的 policy.toml 内容。
func RenderPolicyTemplate(mode string) (string, error) {
	switch mode {
	case "default":
		return config.ExamplePolicyTOML, nil
	case "readonly":
		const target = "# read_only = false"
		const replacement = "read_only = true   "
		if !strings.Contains(config.ExamplePolicyTOML, target) {
			return "", fmt.Errorf("embedded policy template missing %q", target)
		}
		header := "# 由 ssh-remote init 生成（严格只读模式：拒绝 put，exec 仅允许冻结只读命令集合）。\n"
		body := strings.Replace(config.ExamplePolicyTOML, target, replacement, 1)
		return header + body, nil
	default:
		return "", fmt.Errorf("unsupported policy template mode: %s", mode)
	}
}

func runPolicyStep(p *Prompter, policyPath, mode string, skip, force, dryRun, interactive bool) (map[string]any, error) {
	exists := pathExists(policyPath)
	valid := true
	loadErrMsg := ""
	currentReadOnly := false
	if exists {
		pol, err := policy.Load(policyPath)
		if err != nil {
			valid = false
			loadErrMsg = err.Error()
		} else {
			currentReadOnly = pol.ReadOnly
		}
	}

	res := map[string]any{
		"path":      policyPath,
		"exists":    exists,
		"valid":     valid,
		"read_only": currentReadOnly,
		"mode":      "keep",
		"status":    "kept_default",
	}
	if loadErrMsg != "" {
		res["load_error"] = loadErrMsg
	}

	if skip {
		res["status"] = "skipped"
		if interactive {
			p.printf("\n[3/4] policy.toml 安全策略（已通过 --skip-policy 跳过）\n")
		}
		return res, nil
	}

	if interactive {
		p.printf("\n[3/4] 安全策略配置 (policy.toml)\n")
		p.printf("  - 策略路径: %s\n", policyPath)
		switch {
		case !exists:
			p.printf("  - 当前状态: 未创建（CLI 已内置安全默认，不创建也可直接安全使用）\n")
		case valid:
			p.printf("  - 当前状态: 已存在且校验通过（read_only=%v）\n", currentReadOnly)
		default:
			p.printf("  - 当前状态: 已存在但解析失败（%s）\n", loadErrMsg)
		}
	}

	if mode == "" {
		if interactive {
			p.printf("  请选择策略处理方式：\n")
			p.printf("    [1] 保持现状（推荐；无文件时继续使用内置安全默认）\n")
			p.printf("    [2] 生成标准注释模板（默认安全值，便于日后按需放宽/收紧）\n")
			p.printf("    [3] 生成严格只读模板（read_only = true，禁止 put 且仅允许只读命令）\n")
			choice, err := p.readLine("  请输入选项 [1/2/3]（回车默认 1）: ")
			if err != nil && err != io.EOF {
				return nil, err
			}
			switch strings.ToLower(strings.TrimSpace(choice)) {
			case "", "1", "keep":
				mode = "keep"
			case "2", "default":
				mode = "default"
			case "3", "readonly":
				mode = "readonly"
			default:
				mode = "keep"
			}
		} else {
			mode = "keep"
		}
	}

	res["mode"] = mode
	if mode == "keep" {
		if exists {
			res["status"] = "kept_existing"
		} else {
			res["status"] = "kept_default"
		}
		return res, nil
	}

	content, err := RenderPolicyTemplate(mode)
	if err != nil {
		return nil, err
	}

	if exists {
		if dryRun {
			if force || interactive {
				res["status"] = "planned_overwrite"
			} else {
				res["status"] = "kept_existing"
				res["note"] = "existing policy.toml preserved (pass --force to overwrite)"
			}
			return res, nil
		}
		if !force {
			if !interactive {
				res["status"] = "kept_existing"
				res["note"] = "existing policy.toml preserved (pass --force to overwrite)"
				return res, nil
			}
			ok, err := p.confirm("  policy.toml 已存在，确认覆盖原文件？", false)
			if err != nil {
				return nil, err
			}
			if !ok {
				res["status"] = "kept_existing"
				return res, nil
			}
		}
	}

	if dryRun {
		res["status"] = "planned_create"
		res["read_only"] = mode == "readonly"
		return res, nil
	}

	if err := writeFileAtomic(policyPath, []byte(content), 0o600, 0o700); err != nil {
		return nil, err
	}
	pol, err := policy.Load(policyPath)
	if err != nil {
		return nil, fmt.Errorf("generated policy validation failed: %w", err)
	}
	res["exists"] = true
	res["valid"] = true
	res["read_only"] = pol.ReadOnly
	delete(res, "load_error")
	if exists {
		res["status"] = "overwritten"
	} else {
		res["status"] = "created"
	}
	if interactive {
		p.printf("  已写入 %s 并通过严格校验（read_only=%v）。\n", policyPath, pol.ReadOnly)
	}
	return res, nil
}

func runSSHDoctorStep(
	p *Prompter,
	cfg *app.Config,
	sshConfigPath string,
	policyPath string,
	sshBinaryOK bool,
	doctorHost string,
	skipDoctor bool,
	dryRun bool,
	interactive bool,
) (map[string]any, string, error) {
	entries, err := sshconfig.ListHostEntries(sshConfigPath)
	if err != nil {
		return nil, "", err
	}
	hosts := make([]map[string]string, 0, len(entries))
	for _, e := range entries {
		hosts = append(hosts, map[string]string{
			"name":       e.Host,
			"hostname":   e.HostName,
			"user":       e.User,
			"port":       e.Port,
			"proxy_jump": e.ProxyJump,
		})
	}

	section := map[string]any{
		"config_path": sshConfigPath,
		"host_count":  len(hosts),
		"hosts":       hosts,
		"doctor":      nil,
	}

	if interactive {
		p.printf("\n[4/4] SSH Host 扫描与连通性验证\n")
		p.printf("  - SSH 配置路径: %s\n", sshConfigPath)
		if len(entries) == 0 {
			p.printf("  - 未解析到非通配 Host 别名。请按需在 ~/.ssh/config 中添加，例如：\n")
			p.printf("      Host prod-api\n")
			p.printf("          HostName 1.2.3.4\n")
			p.printf("          User ubuntu\n")
			p.printf("          IdentityFile ~/.ssh/id_ed25519\n")
		} else {
			p.printf("  - 已解析 %d 个 Host 别名：\n", len(entries))
			const maxShow = 20
			limit := len(entries)
			if limit > maxShow {
				limit = maxShow
			}
			for i := 0; i < limit; i++ {
				e := entries[i]
				detail := e.HostName
				if e.User != "" && detail != "" {
					detail = e.User + "@" + detail
				}
				if e.ProxyJump != "" {
					detail += " (via " + e.ProxyJump + ")"
				}
				p.printf("      [%d] %-20s %s\n", i+1, e.Host, detail)
			}
			if len(entries) > maxShow {
				p.printf("      ... 另有 %d 个 Host（可直接输入 Host 名称，或运行 ssh-remote hosts 查看完整清单）\n", len(entries)-maxShow)
			}
		}
	}

	if skipDoctor {
		return section, "", nil
	}

	targetHost := strings.TrimSpace(doctorHost)
	if targetHost == "" && interactive && len(entries) > 0 && sshBinaryOK && !dryRun {
		line, err := p.readLine("  输入 Host 编号或名称以运行 doctor 连通性探测（直接回车跳过）: ")
		if err != nil && err != io.EOF {
			return nil, "", err
		}
		if line != "" {
			if num, convErr := strconv.Atoi(line); convErr == nil {
				if num >= 1 && num <= len(entries) {
					targetHost = entries[num-1].Host
				} else {
					p.printf("  编号超出范围，跳过 doctor 探测。\n")
				}
			} else {
				targetHost = line
			}
		}
	}

	if targetHost == "" {
		return section, "", nil
	}

	if dryRun {
		section["doctor"] = map[string]any{
			"host":   targetHost,
			"status": "planned",
		}
		return section, targetHost, nil
	}

	// 准备隔离的配置副本执行 Doctor（不因坏 policy.toml 阻断初始化结果）
	docCfg := *cfg
	docCfg.SSHConfig = sshConfigPath
	docCfg.PolicyPath = policyPath
	if pol, loadErr := policy.Load(policyPath); loadErr == nil {
		docCfg.Policy = pol
	} else {
		docCfg.Policy = policy.Default()
	}

	docEnv := app.Doctor(&docCfg, targetHost)
	var docResult any
	if len(docEnv.Result) > 0 {
		_ = json.Unmarshal(docEnv.Result, &docResult)
	}
	docObj := map[string]any{
		"host":   targetHost,
		"ok":     docEnv.OK,
		"error":  docEnv.Error,
		"result": docResult,
	}
	section["doctor"] = docObj

	if interactive {
		if docEnv.OK {
			probeOK := false
			if m, ok := docResult.(map[string]any); ok {
				if pr, ok := m["probe"].(map[string]any); ok {
					probeOK, _ = pr["probe_ok"].(bool)
				}
			}
			if probeOK {
				p.printf("  doctor %s: 连通探测通过。\n", targetHost)
			} else {
				p.printf("  doctor %s: 配置已找到，但连通探测未通过（详见 JSON result.ssh.doctor）。\n", targetHost)
			}
		} else if docEnv.Error != nil {
			p.printf("  doctor %s: 检查未通过（%s: %s）。\n", targetHost, docEnv.Error.Code, docEnv.Error.Message)
		}
	}

	return section, targetHost, nil
}

func probeLocalEnv(cfg *app.Config) runner.EnvStatus {
	opt := runner.Options{SSHConfig: cfg.SSHConfig}
	if cfg != nil && cfg.Runner != nil {
		return cfg.Runner.EnvStatus(opt)
	}
	return (runner.SystemRunner{}).EnvStatus(opt)
}

func defaultPolicyPathForEnv(env Env) string {
	if env.XDGConfigHome != "" {
		return filepath.Join(env.XDGConfigHome, "ssh-remote", "policy.toml")
	}
	if env.HomeDir != "" {
		return filepath.Join(env.HomeDir, ".config", "ssh-remote", "policy.toml")
	}
	return policy.DefaultPolicyPath()
}

func defaultSSHConfigPathForEnv(env Env) string {
	if env.HomeDir != "" {
		return filepath.Join(env.HomeDir, ".ssh", "config")
	}
	return sshconfig.DefaultConfigPath()
}

func targetStatusBadge(t Target) string {
	switch {
	case t.Installed && !t.NeedsUpdate:
		return "[已安装/最新]"
	case t.Installed && t.NeedsUpdate:
		return "[已安装/可更新]"
	case t.Detected:
		return "[已检测到]"
	default:
		return "[未检测到]"
	}
}

func boolMark(ok bool, yesText, noText string) string {
	if ok {
		return yesText
	}
	return noText
}

func osName(env Env) string {
	if env.GOOS != "" {
		return env.GOOS
	}
	return DefaultEnv().GOOS
}

func joinInts(nums []int) string {
	parts := make([]string, len(nums))
	for i, n := range nums {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}
