// Package policy 实现命令黑名单、写路径白名单与限额（Spec §8）。
package policy

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Policy 生效中的策略快照。
type Policy struct {
	CommandTimeoutMs int64    `toml:"command_timeout_ms"`
	MaxOutputBytes   int      `toml:"max_output_bytes"`
	MaxFileBytes     int64    `toml:"max_file_bytes"`
	MaxCommandChars  int      `toml:"max_command_chars"`
	ReadOnly         bool     `toml:"read_only"`
	CommandAllowlist []string `toml:"command_allowlist"`
	CommandDenylist  []string `toml:"command_denylist"`
	WriteAllowlist   []string `toml:"write_allowlist"`
	ReadDenylist     []string `toml:"read_denylist"`
	LocalDenylist    []string `toml:"local_denylist"`
	AuditLog         string   `toml:"audit_log"`

	denyRes      []*regexp.Regexp // 编译缓存
	allowlistRes []*regexp.Regexp // command_allowlist 编译缓存
}

// Snapshot 为 `ssh-remote policy` 子命令导出的冻结 JSON 快照结构（空切片序列化为 []）。
type Snapshot struct {
	PolicyPath       string   `json:"policy_path"`
	CommandTimeoutMs int64    `json:"command_timeout_ms"`
	MaxOutputBytes   int      `json:"max_output_bytes"`
	MaxFileBytes     int64    `json:"max_file_bytes"`
	MaxCommandChars  int      `json:"max_command_chars"`
	ReadOnly         bool     `json:"read_only"`
	CommandDenylist  []string `json:"command_denylist"`
	CommandAllowlist []string `json:"command_allowlist"`
	WriteAllowlist   []string `json:"write_allowlist"`
	ReadDenylist     []string `json:"read_denylist"`
	LocalDenylist    []string `json:"local_denylist"`
	AuditLog         string   `json:"audit_log"`
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return append([]string(nil), s...)
}

// Snapshot 返回当前策略的冻结 JSON 快照视图（避免上层手工枚举字段）。
func (p *Policy) Snapshot(policyPath string) Snapshot {
	return Snapshot{
		PolicyPath:       policyPath,
		CommandTimeoutMs: p.CommandTimeoutMs,
		MaxOutputBytes:   p.MaxOutputBytes,
		MaxFileBytes:     p.MaxFileBytes,
		MaxCommandChars:  p.MaxCommandChars,
		ReadOnly:         p.ReadOnly,
		CommandDenylist:  nonNilSlice(p.CommandDenylist),
		CommandAllowlist: nonNilSlice(p.CommandAllowlist),
		WriteAllowlist:   nonNilSlice(p.WriteAllowlist),
		ReadDenylist:     nonNilSlice(p.ReadDenylist),
		LocalDenylist:    nonNilSlice(p.LocalDenylist),
		AuditLog:         p.AuditLog,
	}
}

// Default 返回内置安全默认（无 policy 文件时可用）。
func Default() *Policy {
	p := &Policy{
		CommandTimeoutMs: 60_000,
		MaxOutputBytes:   1_048_576,
		MaxFileBytes:     5_242_880,
		MaxCommandChars:  DefaultMaxCommandChars,
		CommandDenylist:  defaultDenylist(),
		WriteAllowlist:   []string{"/tmp/", "~/agent-drop/"},
		ReadDenylist:     defaultReadDenylist(),
		LocalDenylist:    defaultLocalDenylist(),
	}
	_ = p.compile()
	return p
}

// Load 加载默认并与文件覆写合并；文件不存在则纯默认。
// 通过 go-toml/v2 DisallowUnknownFields 严格拒绝未知键，避免拼写导致策略静默失效；
// 列表键采用覆盖式替换（例如 `read_denylist = []` 会清空对应默认列表）。
func Load(filePath string) (*Policy, error) {
	p := Default()
	if filePath == "" {
		return p, nil
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return p, nil
		}
		return nil, err
	}
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(p); err != nil {
		var strictErr *toml.StrictMissingError
		if errors.As(err, &strictErr) {
			return nil, fmt.Errorf("unknown policy key: %s", strictErr.Error())
		}
		return nil, fmt.Errorf("parse policy: %w", err)
	}
	if err := p.compile(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Policy) compile() error {
	p.denyRes = p.denyRes[:0]
	for _, pat := range p.CommandDenylist {
		re, err := regexp.Compile(pat)
		if err != nil {
			return fmt.Errorf("bad denylist pattern %q: %w", pat, err)
		}
		p.denyRes = append(p.denyRes, re)
	}
	p.allowlistRes = p.allowlistRes[:0]
	for _, pat := range p.CommandAllowlist {
		re, err := regexp.Compile(pat)
		if err != nil {
			return fmt.Errorf("bad allowlist pattern %q: %w", pat, err)
		}
		p.allowlistRes = append(p.allowlistRes, re)
	}
	return nil
}

// checkCommandLength 校验命令串长度是否超过 max_command_chars。
func (p *Policy) checkCommandLength(cmds ...string) error {
	limit := p.MaxCommandChars
	if limit <= 0 {
		limit = DefaultMaxCommandChars
	}
	for _, c := range cmds {
		if c == "" {
			continue
		}
		if len(c) > limit {
			return fmt.Errorf("command exceeds max length %d", limit)
		}
	}
	return nil
}

// checkAllowlist 当 command_allowlist 非空时，命令须匹配至少一条白名单正则。
func (p *Policy) checkAllowlist(cmds ...string) error {
	if len(p.allowlistRes) == 0 {
		return nil
	}
	for _, c := range cmds {
		if c == "" {
			continue
		}
		allowed := false
		for _, re := range p.allowlistRes {
			if re.MatchString(c) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("command not in allowlist")
		}
	}
	return nil
}

// CheckReadOnly 当 read_only 为 true 时拒绝写操作（Put 等）；Exec 请统一使用 CheckExec。
func (p *Policy) CheckReadOnly() error {
	if p.ReadOnly {
		return fmt.Errorf("policy is read-only")
	}
	return nil
}

// checkReadOnlyCommand 校验单条命令是否属于只读冻结集合；含 shell 控制符一律拒绝。
func checkReadOnlyCommand(cmd string) error {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return fmt.Errorf("read-only mode: empty command")
	}
	// 只读面禁止管道、替换、链式执行与多行换行等 shell 控制结构
	for _, ch := range cmd {
		switch ch {
		case ';', '&', '|', '<', '>', '`', '$', '(', ')', '{', '}', '\n', '\r':
			return fmt.Errorf("read-only mode: shell control character %q not allowed", string(ch))
		}
	}
	words := strings.Fields(cmd)
	for len(words) > 0 {
		w := strings.ToLower(words[0])
		if _, ok := prefixWrappers[w]; ok {
			words = words[1:]
			continue
		}
		break
	}
	if len(words) == 0 {
		return fmt.Errorf("read-only mode: no command word")
	}
	if _, ok := readOnlySingleWords[strings.ToLower(words[0])]; ok {
		return nil
	}
	if len(words) >= 2 {
		two := strings.ToLower(words[0] + " " + words[1])
		if _, ok := readOnlyTwoWordPrefixes[two]; ok {
			return nil
		}
	}
	return fmt.Errorf("read-only mode: command %q not allowed", words[0])
}

// CheckExec 原子执行 exec 子命令的全部策略校验，调用方无需也无法拆开漏调只读检查。
// 顺序：长度 → 白名单 → 黑名单（denylist + 命令位硬安全网）→ 只读冻结集合（仅对 userCmd 判定，避免 --workdir 包装引入的 && 误杀）。
func (p *Policy) CheckExec(userCmd, finalCmd string) error {
	cmds := []string{userCmd}
	if finalCmd != "" && finalCmd != userCmd {
		cmds = append(cmds, finalCmd)
	}
	if err := p.checkCommandLength(cmds...); err != nil {
		return err
	}
	if err := p.checkAllowlist(cmds...); err != nil {
		return err
	}
	for _, c := range cmds {
		if c == "" {
			continue
		}
		for i, re := range p.denyRes {
			if re.MatchString(c) {
				return fmt.Errorf("command denied by denylist pattern %q", p.CommandDenylist[i])
			}
		}
		if err := checkInvokedDeny(c); err != nil {
			return err
		}
	}
	if p.ReadOnly {
		return checkReadOnlyCommand(userCmd)
	}
	return nil
}

// invokedDenyWords 必须以 shell 命令位置出现才拒绝（避免 last reboot 等误杀）。
var invokedDenyWords = []string{"reboot", "shutdown", "halt", "poweroff", "eval"}

func checkInvokedDeny(cmd string) error {
	for _, word := range invokedDenyWords {
		if isInvokedWord(cmd, word) {
			return fmt.Errorf("command denied: invoked %q", word)
		}
	}
	return nil
}

// prefixWrappers 出现在段首时可跳过，继续找真正命令词。
var prefixWrappers = map[string]struct{}{
	"sudo": {}, "nohup": {}, "command": {}, "env": {}, "time": {}, "stdbuf": {},
}

func isInvokedWord(cmd, word string) bool {
	for _, seg := range splitCommandSegments(cmd) {
		if w := firstCommandWord(seg); strings.EqualFold(w, word) {
			return true
		}
	}
	return false
}

func splitCommandSegments(cmd string) []string {
	var segments []string
	var current strings.Builder
	for i := 0; i < len(cmd); i++ {
		if i+1 < len(cmd) && cmd[i:i+2] == "&&" {
			segments = append(segments, current.String())
			current.Reset()
			i++
			continue
		}
		if i+1 < len(cmd) && cmd[i:i+2] == "||" {
			segments = append(segments, current.String())
			current.Reset()
			i++
			continue
		}
		switch cmd[i] {
		case ';', '|', '&', '(', '{', '\n':
			segments = append(segments, current.String())
			current.Reset()
		default:
			current.WriteByte(cmd[i])
		}
	}
	segments = append(segments, current.String())
	return segments
}

func firstCommandWord(seg string) string {
	words := strings.Fields(strings.TrimSpace(seg))
	for len(words) > 0 {
		w := strings.ToLower(words[0])
		if _, ok := prefixWrappers[w]; ok {
			words = words[1:]
			continue
		}
		return words[0]
	}
	return ""
}

// HomeResolver 惰性解析远端 $HOME 的回调；仅当本地预检未拒绝且路径含 ~/ 前缀时才会调用。
type HomeResolver func() (string, error)

// HomeResolveError 包装远端 $HOME 惰性解析失败（区别于策略拒绝，供调用方映射为 connect 错误）。
type HomeResolveError struct {
	Err error
}

func (e *HomeResolveError) Error() string {
	return "resolve remote home: " + e.Err.Error()
}

func (e *HomeResolveError) Unwrap() error {
	return e.Err
}

// cleanPOSIXPath 按 POSIX 规则规范化路径，避免在 Windows 上误用 filepath.Clean 触发盘符/UNC 语义。
func cleanPOSIXPath(p string) string {
	return path.Clean(strings.ReplaceAll(p, "\\", "/"))
}

// hasDotDotSegment 在 path.Clean 折叠前拦截任意 `..` 路径段，避免 ~/../etc/passwd 被规范化抹平。
func hasDotDotSegment(p string) bool {
	norm := strings.ReplaceAll(p, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isTildePath(p string) bool {
	return p == "~" || strings.HasPrefix(p, "~/")
}

// normalizeRemotePath 校验远端 POSIX 路径的基础语法（非空、无 .. 段、绝对或 ~/ 开头）。
func normalizeRemotePath(remotePath string) (string, error) {
	if remotePath == "" {
		return "", fmt.Errorf("remote path is empty")
	}
	if hasDotDotSegment(remotePath) {
		return "", fmt.Errorf("remote path must not contain ..")
	}
	clean := cleanPOSIXPath(remotePath)
	if clean == "." || clean == "" {
		return "", fmt.Errorf("remote path is empty")
	}
	if strings.Contains(clean, "..") {
		return "", fmt.Errorf("remote path must not contain ..")
	}
	if !strings.HasPrefix(clean, "/") && !isTildePath(clean) {
		return "", fmt.Errorf("remote path must be absolute or start with ~/")
	}
	return clean, nil
}

func resolveTildePath(clean string, resolveHome HomeResolver) (remoteHome, expanded string, err error) {
	if resolveHome == nil {
		return "", "", fmt.Errorf("cannot expand ~ without remote home")
	}
	home, err := resolveHome()
	if err != nil {
		return "", "", &HomeResolveError{Err: err}
	}
	if home == "" {
		return "", "", fmt.Errorf("cannot expand ~ without remote home")
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(clean, "~"), "/")
	expanded = cleanPOSIXPath(home + "/" + rest)
	return home, expanded, nil
}

// CheckWritePath 校验 put 远端路径是否在写路径白名单内，并返回可直接传给 scp/mkdir 的规范化路径。
// 绝对路径纯本地判定（不触发 resolveHome）；~/ 路径先本地校验语法与 .. 段，再惰性解析远端 $HOME。
func (p *Policy) CheckWritePath(remotePath string, resolveHome HomeResolver) (string, error) {
	clean, err := normalizeRemotePath(remotePath)
	if err != nil {
		return "", err
	}

	candidates := []string{clean}
	resolved := clean
	remoteHome := ""
	if isTildePath(clean) {
		var expanded string
		remoteHome, expanded, err = resolveTildePath(clean, resolveHome)
		if err != nil {
			return "", err
		}
		candidates = append(candidates, expanded)
		resolved = expanded
	}

	for _, entry := range p.WriteAllowlist {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		expandedEntry := expandHomeEntry(entry, remoteHome)
		for _, cand := range candidates {
			if matchAllow(expandedEntry, cand) || matchAllow(entry, cand) {
				return resolved, nil
			}
		}
	}
	return "", fmt.Errorf("remote path not in write allowlist: %s", remotePath)
}

// matchAllow：条目以 / 结尾则前缀匹配，否则精确匹配（Spec：明确文件全路径或目录前缀）。
func matchAllow(entry, target string) bool {
	if entry == "" {
		return false
	}
	// ~/ 形式：用前缀语义
	if strings.HasPrefix(entry, "~/") {
		if strings.HasPrefix(target, "~/") || target == entry {
			if strings.HasSuffix(entry, "/") {
				return strings.HasPrefix(target, entry) || target+"/" == entry
			}
			return target == entry || strings.HasPrefix(target, entry+"/")
		}
	}
	if strings.HasSuffix(entry, "/") {
		return strings.HasPrefix(target, entry) || target+"/" == entry || target == strings.TrimSuffix(entry, "/")
	}
	return target == entry
}

// CheckReadPath 校验 get 远端路径是否命中读路径黑名单或硬编码 /.ssh/ 安全网。
// 本地预检阶段零网络拦截语法错误、硬编码 /.ssh/ 与可不依赖 $HOME 判定的黑名单项；
// 仅当路径以 ~/ 开头且本地预检通过时，才惰性调用 resolveHome 展开并复检绝对路径规则。
func (p *Policy) CheckReadPath(remotePath string, resolveHome HomeResolver) error {
	clean, err := normalizeRemotePath(remotePath)
	if err != nil {
		return err
	}
	if p.matchesRemoteReadDeny(clean, "") {
		return fmt.Errorf("remote read path denied: %s", remotePath)
	}
	if !isTildePath(clean) {
		return nil
	}
	remoteHome, expanded, err := resolveTildePath(clean, resolveHome)
	if err != nil {
		return err
	}
	if p.matchesRemoteReadDeny(expanded, remoteHome) {
		return fmt.Errorf("remote read path denied: %s", remotePath)
	}
	return nil
}

func (p *Policy) matchesRemoteReadDeny(target, remoteHome string) bool {
	// 硬编码安全网：任意路径含 /.ssh/ 段一律拒读（与 CheckLocalDest 对 .git 段同思路），
	// 不受 read_denylist=[] 配置放宽影响。
	if containsSSHSegment(target) {
		return true
	}
	for _, entry := range p.ReadDenylist {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		expandedEntry := expandHomeEntry(entry, remoteHome)
		if matchDeny(entry, expandedEntry, target) {
			return true
		}
	}
	return false
}

func expandHomeEntry(entry, home string) string {
	if !strings.HasPrefix(entry, "~/") || home == "" {
		return entry
	}
	expanded := cleanPOSIXPath(home + "/" + strings.TrimPrefix(entry, "~/"))
	if strings.HasSuffix(entry, "/") && !strings.HasSuffix(expanded, "/") {
		expanded += "/"
	}
	return expanded
}

// matchDeny：authorized_keys 为后缀匹配；条目以 / 结尾为前缀（含目录本身）；否则精确。
func matchDeny(entry, expandedEntry, target string) bool {
	if entry == "authorized_keys" {
		return strings.HasSuffix(target, "authorized_keys") || strings.HasSuffix(target, "/authorized_keys")
	}
	for _, e := range []string{expandedEntry, entry} {
		if e == "" {
			continue
		}
		if strings.HasPrefix(e, "~/") {
			if strings.HasSuffix(e, "/") {
				if strings.HasPrefix(target, e) || target+"/" == e {
					return true
				}
			} else if target == e || strings.HasPrefix(target, e+"/") {
				return true
			}
			continue
		}
		if strings.HasSuffix(e, "/") {
			if strings.HasPrefix(target, e) || target+"/" == e || target == strings.TrimSuffix(e, "/") {
				return true
			}
			continue
		}
		if target == e {
			return true
		}
	}
	return false
}

// CheckLocalSource 校验 put 本机源路径是否命中 local_denylist。
func (p *Policy) CheckLocalSource(localPath, homeDir string) error {
	return p.checkLocalSourceWithCase(localPath, homeDir, runtime.GOOS == "windows")
}

func (p *Policy) checkLocalSourceWithCase(localPath, homeDir string, caseInsensitive bool) error {
	if localPath == "" {
		return fmt.Errorf("local path is empty")
	}
	clean := filepath.Clean(localPath)
	if err := p.checkLocalDenylistWithCase(clean, homeDir, caseInsensitive); err != nil {
		return err
	}
	return nil
}

// CheckLocalDest 校验 get 本机目标路径：local_denylist 与仓库 .git/ 均拒绝。
func (p *Policy) CheckLocalDest(localPath, homeDir, repoRoot string) error {
	return p.checkLocalDestWithCase(localPath, homeDir, repoRoot, runtime.GOOS == "windows")
}

func (p *Policy) checkLocalDestWithCase(localPath, homeDir, repoRoot string, caseInsensitive bool) error {
	if localPath == "" {
		return fmt.Errorf("local path is empty")
	}
	clean := filepath.Clean(localPath)
	if err := p.checkLocalDenylistWithCase(clean, homeDir, caseInsensitive); err != nil {
		return err
	}
	if isRepoGitPathWithCase(clean, repoRoot, caseInsensitive) || containsGitSegmentWithCase(clean, caseInsensitive) {
		return fmt.Errorf("local dest path denied: %s", localPath)
	}
	return nil
}

// checkLocalDenylistWithCase 校验本机路径是否命中 local_denylist；
// 在 Windows（大小写不敏感文件系统）上按小写折叠匹配，避免通过改变目录大小写绕过 ~/.ssh/ 拦截。
func (p *Policy) checkLocalDenylistWithCase(localPath, homeDir string, caseInsensitive bool) error {
	norm := cleanPOSIXPath(filepath.ToSlash(localPath))
	candidates := []string{norm}
	if abs, err := filepath.Abs(localPath); err == nil {
		absNorm := cleanPOSIXPath(filepath.ToSlash(abs))
		if absNorm != norm {
			candidates = append(candidates, absNorm)
		}
	}
	for _, entry := range p.LocalDenylist {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		entrySlash := strings.ReplaceAll(entry, "\\", "/")
		expandedEntry := expandHomeEntry(entrySlash, homeDir)
		for _, cand := range candidates {
			e1, e2, c := entrySlash, expandedEntry, cand
			if caseInsensitive {
				e1 = strings.ToLower(e1)
				e2 = strings.ToLower(e2)
				c = strings.ToLower(c)
			}
			if matchDeny(e1, e2, c) {
				return fmt.Errorf("local path denied: %s", localPath)
			}
		}
	}
	return nil
}

func containsGitSegmentWithCase(p string, caseInsensitive bool) bool {
	norm := cleanPOSIXPath(filepath.ToSlash(p))
	if caseInsensitive {
		norm = strings.ToLower(norm)
	}
	if norm == ".git" || strings.HasPrefix(norm, ".git/") || strings.Contains(norm, "/.git/") {
		return true
	}
	return strings.HasSuffix(norm, "/.git")
}

// containsSSHSegment 拒绝任意路径中的 /.ssh/ 段（含末尾 /.ssh）。
func containsSSHSegment(p string) bool {
	norm := cleanPOSIXPath(p)
	if strings.Contains(norm, "/.ssh/") {
		return true
	}
	return strings.HasSuffix(norm, "/.ssh")
}

func isRepoGitPathWithCase(p, repoRoot string, caseInsensitive bool) bool {
	if repoRoot == "" {
		return false
	}
	repoNorm := cleanPOSIXPath(filepath.ToSlash(repoRoot))
	targetNorm := cleanPOSIXPath(filepath.ToSlash(p))
	if caseInsensitive {
		repoNorm = strings.ToLower(repoNorm)
		targetNorm = strings.ToLower(targetNorm)
	}
	gitDir := strings.TrimRight(repoNorm, "/") + "/.git"
	if targetNorm == gitDir || strings.HasPrefix(targetNorm, gitDir+"/") {
		return true
	}
	rel, err := filepath.Rel(filepath.Clean(repoRoot), filepath.Clean(p))
	if err != nil {
		return false
	}
	rel = cleanPOSIXPath(filepath.ToSlash(rel))
	if caseInsensitive {
		rel = strings.ToLower(rel)
	}
	return rel == ".git" || strings.HasPrefix(rel, ".git/")
}

// DefaultPolicyPath 返回用户级默认 policy 路径。
func DefaultPolicyPath() string {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "ssh-remote", "policy.toml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "ssh-remote", "policy.toml")
}
