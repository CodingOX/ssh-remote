// Package setup 实现 ssh-remote 的引导式初始化（init）与内嵌 Agent Skill 增量安装（install-skill）。
package setup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/CodingOX/ssh-remote/skill"
)

const skillDirName = "ssh-remote"

// Env 封装路径解析与平台探测依赖，便于单测注入临时目录与伪造平台，避免污染真实 $HOME。
type Env struct {
	HomeDir       string
	WorkDir       string
	CodexHome     string
	XDGConfigHome string
	GOOS          string
}

// DefaultEnv 从当前进程环境读取路径上下文。
func DefaultEnv() Env {
	home, _ := os.UserHomeDir()
	wd, _ := os.Getwd()
	return Env{
		HomeDir:       home,
		WorkDir:       wd,
		CodexHome:     strings.TrimSpace(os.Getenv("CODEX_HOME")),
		XDGConfigHome: strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")),
		GOOS:          runtime.GOOS,
	}
}

func (e Env) isWindows() bool {
	if e.GOOS != "" {
		return e.GOOS == "windows"
	}
	return runtime.GOOS == "windows"
}

// BundleFile 表示内嵌 Skill 包中的单个文件。
type BundleFile struct {
	RelPath string // 统一 POSIX 相对路径，如 SKILL.md、references/json-contract.md
	Data    []byte
	SHA256  string
}

// LoadBundle 从 skill.BundleFS 读取所有内嵌文件并按路径排序。
func LoadBundle() ([]BundleFile, error) {
	return loadBundleFromFS(skill.BundleFS, skillDirName)
}

func loadBundleFromFS(fsys fs.FS, root string) ([]BundleFile, error) {
	var files []BundleFile
	err := fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, root+"/")
		if rel == "" || rel == p {
			return fmt.Errorf("unexpected bundle path: %s", p)
		}
		sum := sha256.Sum256(data)
		files = append(files, BundleFile{
			RelPath: rel,
			Data:    data,
			SHA256:  hex.EncodeToString(sum[:]),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load embedded skill bundle: %w", err)
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].RelPath < files[j].RelPath
	})
	if len(files) == 0 {
		return nil, fmt.Errorf("embedded skill bundle is empty")
	}
	return files, nil
}

// Target 表示一个可安装的 Agent Skill 目标目录及其探测状态。
type Target struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Scope       string `json:"scope"` // "project" | "user" | "custom"
	Path        string `json:"path"`
	Detected    bool   `json:"detected"`
	Installed   bool   `json:"installed"`
	NeedsUpdate bool   `json:"needs_update"`
}

// FilePlan 描述单个 Skill 文件的同步动作。
type FilePlan struct {
	Path   string `json:"path"`
	Action string `json:"action"` // "create" | "update" | "unchanged"
	Bytes  int    `json:"bytes"`
}

// TargetResult 描述单个目标目录的计划或实际同步结果。
type TargetResult struct {
	ID       string     `json:"id"`
	Label    string     `json:"label"`
	Scope    string     `json:"scope"`
	Path     string     `json:"path"`
	Detected bool       `json:"detected"`
	Status   string     `json:"status"` // "planned" | "installed" | "updated" | "up_to_date" | "skipped"
	Files    []FilePlan `json:"files"`
}

// BuiltinTargetIDs 返回所有内置支持的 Agent 目标 ID（按展示顺序）。
func BuiltinTargetIDs() []string {
	return []string{
		"agents",
		"claude",
		"pi",
		"codex",
		"gemini",
		"antigravity",
		"cursor",
		"opencode",
	}
}

// DetectTargets 探测本机所有内置 Agent Skill 目录与当前安装状态。
func DetectTargets(env Env, bundle []BundleFile) []Target {
	type spec struct {
		id         string
		label      string
		scope      string
		skillDir   string
		detectDirs []string
	}

	home := env.HomeDir
	wd := env.WorkDir

	codexBase := env.CodexHome
	if codexBase == "" && home != "" {
		codexBase = filepath.Join(home, ".codex")
	}
	xdgBase := env.XDGConfigHome
	if xdgBase == "" && home != "" {
		xdgBase = filepath.Join(home, ".config")
	}

	var specs []spec
	if wd != "" {
		specs = append(specs, spec{
			id:         "agents",
			label:      "通用项目级 (.agents/skills)",
			scope:      "project",
			skillDir:   filepath.Join(wd, ".agents", "skills", skillDirName),
			detectDirs: []string{filepath.Join(wd, ".agents")},
		})
	}
	if home != "" {
		specs = append(specs,
			spec{
				id:         "claude",
				label:      "Claude Code",
				scope:      "user",
				skillDir:   filepath.Join(home, ".claude", "skills", skillDirName),
				detectDirs: []string{filepath.Join(home, ".claude")},
			},
			spec{
				id:         "pi",
				label:      "pi",
				scope:      "user",
				skillDir:   filepath.Join(home, ".pi", "agent", "skills", skillDirName),
				detectDirs: []string{filepath.Join(home, ".pi")},
			},
		)
	}
	if codexBase != "" {
		specs = append(specs, spec{
			id:         "codex",
			label:      "Codex",
			scope:      "user",
			skillDir:   filepath.Join(codexBase, "skills", skillDirName),
			detectDirs: []string{codexBase},
		})
	}
	if home != "" {
		specs = append(specs,
			spec{
				id:       "gemini",
				label:    "Gemini CLI",
				scope:    "user",
				skillDir: filepath.Join(home, ".gemini", "skills", skillDirName),
				// 区分 Gemini CLI 与 Antigravity，避免仅装 Antigravity 时误判 Gemini CLI。
				detectDirs: []string{
					filepath.Join(home, ".gemini", "skills"),
					filepath.Join(home, ".gemini", "settings.json"),
					filepath.Join(home, ".gemini", "GEMINI.md"),
				},
			},
			spec{
				id:       "antigravity",
				label:    "Antigravity",
				scope:    "user",
				skillDir: filepath.Join(home, ".gemini", "config", "skills", skillDirName),
				detectDirs: []string{
					filepath.Join(home, ".gemini", "config", "skills"),
					filepath.Join(home, ".gemini", "config"),
					filepath.Join(home, ".gemini", "antigravity-cli"),
					filepath.Join(home, ".gemini", "antigravity"),
				},
			},
			spec{
				id:         "cursor",
				label:      "Cursor",
				scope:      "user",
				skillDir:   filepath.Join(home, ".cursor", "skills", skillDirName),
				detectDirs: []string{filepath.Join(home, ".cursor")},
			},
		)
	}
	if xdgBase != "" {
		specs = append(specs, spec{
			id:         "opencode",
			label:      "OpenCode",
			scope:      "user",
			skillDir:   filepath.Join(xdgBase, "opencode", "skills", skillDirName),
			detectDirs: []string{filepath.Join(xdgBase, "opencode")},
		})
	}

	targets := make([]Target, 0, len(specs))
	for _, s := range specs {
		t := Target{
			ID:       s.id,
			Label:    s.label,
			Scope:    s.scope,
			Path:     filepath.Clean(s.skillDir),
			Detected: anyPathExists(s.detectDirs...),
		}
		inspectInstalledStatus(&t, bundle)
		if t.Installed {
			t.Detected = true
		}
		targets = append(targets, t)
	}
	return targets
}

// ResolveCustomTarget 将用户传入的自定义目录规范化为 Target。
// 若路径末段不是 ssh-remote，则自动追加 ssh-remote 子目录，避免散落覆盖父目录。
func ResolveCustomTarget(env Env, rawDir string, bundle []BundleFile) (Target, error) {
	rawDir = strings.TrimSpace(rawDir)
	if rawDir == "" {
		return Target{}, fmt.Errorf("custom skill directory is empty")
	}
	expanded := expandLocalHome(rawDir, env.HomeDir)
	abs, err := filepath.Abs(expanded)
	if err != nil {
		return Target{}, fmt.Errorf("resolve custom dir %q: %w", rawDir, err)
	}
	clean := filepath.Clean(abs)
	base := filepath.Base(clean)
	if env.isWindows() {
		if !strings.EqualFold(base, skillDirName) {
			clean = filepath.Join(clean, skillDirName)
		}
	} else if base != skillDirName {
		clean = filepath.Join(clean, skillDirName)
	}
	if err := validateSkillDestPath(clean, env); err != nil {
		return Target{}, err
	}
	t := Target{
		ID:       "custom",
		Label:    "自定义目录",
		Scope:    "custom",
		Path:     clean,
		Detected: pathExists(filepath.Dir(clean)) || pathExists(clean),
	}
	inspectInstalledStatus(&t, bundle)
	return t, nil
}

// SelectTargets 根据 --target ID 列表与 --dir 自定义目录解析最终目标集合（自动去重）。
func SelectTargets(env Env, allTargets []Target, targetIDs []string, customDirs []string, bundle []BundleFile) ([]Target, error) {
	byID := make(map[string]Target, len(allTargets))
	for _, t := range allTargets {
		byID[t.ID] = t
	}

	var selected []Target
	seen := make(map[string]struct{})
	addUnique := func(t Target) {
		key := normalizePathKey(t.Path, env.isWindows())
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		selected = append(selected, t)
	}

	for _, raw := range targetIDs {
		for _, part := range strings.Split(raw, ",") {
			id := strings.ToLower(strings.TrimSpace(part))
			if id == "" {
				continue
			}
			if id == "all" {
				for _, t := range allTargets {
					addUnique(t)
				}
				continue
			}
			t, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("unknown skill target %q (supported: %s, all)",
					id, strings.Join(BuiltinTargetIDs(), ", "))
			}
			addUnique(t)
		}
	}

	for _, dir := range customDirs {
		t, err := ResolveCustomTarget(env, dir, bundle)
		if err != nil {
			return nil, err
		}
		addUnique(t)
	}

	return selected, nil
}

// DefaultDetectedTargets 返回本机自动探测到的用户级目标（若仅探测到项目级也纳入）。
func DefaultDetectedTargets(allTargets []Target) []Target {
	var detected []Target
	for _, t := range allTargets {
		if t.Detected {
			detected = append(detected, t)
		}
	}
	return detected
}

// PlanTarget 计算将 bundle 增量同步到目标目录的文件级变更计划（只读，不修改磁盘）。
func PlanTarget(target Target, bundle []BundleFile) (TargetResult, error) {
	plans := make([]FilePlan, 0, len(bundle))
	for _, f := range bundle {
		dest := filepath.Join(target.Path, filepath.FromSlash(f.RelPath))
		action := "create"
		existing, err := os.ReadFile(dest)
		if err == nil {
			if bytes.Equal(existing, f.Data) {
				action = "unchanged"
			} else {
				action = "update"
			}
		} else if !os.IsNotExist(err) {
			return TargetResult{}, fmt.Errorf("read %s: %w", dest, err)
		}
		plans = append(plans, FilePlan{
			Path:   f.RelPath,
			Action: action,
			Bytes:  len(f.Data),
		})
	}
	return TargetResult{
		ID:       target.ID,
		Label:    target.Label,
		Scope:    target.Scope,
		Path:     target.Path,
		Detected: target.Detected,
		Status:   "planned",
		Files:    plans,
	}, nil
}

// ApplyTarget 按增量计划将 bundle 文件写入目标目录。
// 只增改内嵌清单内的文件，严禁删除目标目录中用户额外维护的定制文件。
func ApplyTarget(target Target, bundle []BundleFile, env Env, dryRun bool) (TargetResult, error) {
	if err := validateSkillDestPath(target.Path, env); err != nil {
		return TargetResult{}, err
	}
	res, err := PlanTarget(target, bundle)
	if err != nil {
		return TargetResult{}, err
	}
	if dryRun {
		return res, nil
	}

	var created, updated int
	byRel := make(map[string]BundleFile, len(bundle))
	for _, f := range bundle {
		byRel[f.RelPath] = f
	}

	for _, fp := range res.Files {
		if fp.Action == "unchanged" {
			continue
		}
		f := byRel[fp.Path]
		dest := filepath.Join(target.Path, filepath.FromSlash(fp.Path))
		if err := writeFileAtomic(dest, f.Data, 0o644, 0o755); err != nil {
			return TargetResult{}, err
		}
		if fp.Action == "create" {
			created++
		} else {
			updated++
		}
	}

	switch {
	case created == 0 && updated == 0:
		res.Status = "up_to_date"
	case updated == 0 && created == len(res.Files):
		res.Status = "installed"
	default:
		res.Status = "updated"
	}
	return res, nil
}

// BundledFilePaths 返回内嵌 Skill 清单的相对路径列表。
func BundledFilePaths(bundle []BundleFile) []string {
	out := make([]string, 0, len(bundle))
	for _, f := range bundle {
		out = append(out, f.RelPath)
	}
	return out
}

func inspectInstalledStatus(t *Target, bundle []BundleFile) {
	skillMD := filepath.Join(t.Path, "SKILL.md")
	if !pathExists(skillMD) {
		return
	}
	t.Installed = true
	for _, f := range bundle {
		dest := filepath.Join(t.Path, filepath.FromSlash(f.RelPath))
		existing, err := os.ReadFile(dest)
		if err != nil || !bytes.Equal(existing, f.Data) {
			t.NeedsUpdate = true
			return
		}
	}
}

func validateSkillDestPath(destPath string, env Env) error {
	if strings.TrimSpace(destPath) == "" {
		return fmt.Errorf("skill destination path is empty")
	}
	norm := path.Clean(strings.ReplaceAll(filepath.ToSlash(destPath), "\\", "/"))
	check := norm
	if env.isWindows() {
		check = strings.ToLower(check)
	}
	// 底线防护：禁止把 Skill 写进 .git 或 .ssh 目录
	if check == ".git" || strings.HasPrefix(check, ".git/") || strings.Contains(check, "/.git/") || strings.HasSuffix(check, "/.git") {
		return fmt.Errorf("refusing to install skill inside .git directory: %s", destPath)
	}
	if strings.Contains(check, "/.ssh/") || strings.HasSuffix(check, "/.ssh") {
		return fmt.Errorf("refusing to install skill inside .ssh directory: %s", destPath)
	}
	return nil
}

func expandLocalHome(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

func normalizePathKey(p string, caseInsensitive bool) string {
	clean := filepath.Clean(p)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if caseInsensitive {
		return strings.ToLower(clean)
	}
	return clean
}

func anyPathExists(paths ...string) bool {
	for _, p := range paths {
		if pathExists(p) {
			return true
		}
	}
	return false
}

func pathExists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// writeFileAtomic 先写入同目录临时文件再原子重命名，避免中断留下半截文件。
func writeFileAtomic(dest string, data []byte, fileMode, dirMode os.FileMode) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return fmt.Errorf("create dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".ssh-remote-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write %s: %w", dest, err)
	}
	if err := tmp.Chmod(fileMode); err != nil {
		cleanup()
		return fmt.Errorf("chmod %s: %w", dest, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp file for %s: %w", dest, err)
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename temp file to %s: %w", dest, err)
	}
	return nil
}
