package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadBundleContainsSkillAndReferences(t *testing.T) {
	bundle, err := LoadBundle()
	if err != nil {
		t.Fatalf("LoadBundle: %v", err)
	}
	got := make(map[string]BundleFile, len(bundle))
	for _, f := range bundle {
		got[f.RelPath] = f
		if len(f.Data) == 0 || f.SHA256 == "" {
			t.Fatalf("empty data or hash for %s", f.RelPath)
		}
	}
	required := []string{
		"SKILL.md",
		"references/configuration.md",
		"references/installation.md",
		"references/json-contract.md",
		"references/safety-and-transfer.md",
	}
	for _, rel := range required {
		if _, ok := got[rel]; !ok {
			t.Fatalf("missing required bundled file %q (have: %v)", rel, BundledFilePaths(bundle))
		}
	}
}

func TestDetectTargetsCoversAllBuiltinAgents(t *testing.T) {
	bundle, err := LoadBundle()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	work := filepath.Join(tmp, "repo")
	codexHome := filepath.Join(tmp, "custom-codex")
	xdgHome := filepath.Join(tmp, "xdg-cfg")

	// 仅创建部分 Agent 目录，验证探测精准且 Gemini CLI 与 Antigravity 互不误判
	for _, dir := range []string{
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".gemini", "config", "skills"),
		filepath.Join(home, ".cursor"),
		codexHome,
		filepath.Join(xdgHome, "opencode"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	env := Env{
		HomeDir:       home,
		WorkDir:       work,
		CodexHome:     codexHome,
		XDGConfigHome: xdgHome,
		GOOS:          "linux",
	}
	targets := DetectTargets(env, bundle)
	if len(targets) != len(BuiltinTargetIDs()) {
		t.Fatalf("targets count=%d want %d", len(targets), len(BuiltinTargetIDs()))
	}

	byID := make(map[string]Target, len(targets))
	for _, tg := range targets {
		byID[tg.ID] = tg
	}

	wantDetected := map[string]bool{
		"agents":      false,
		"claude":      true,
		"pi":          false,
		"codex":       true,
		"gemini":      false, // 仅有 .gemini/config/skills 时不应误判 Gemini CLI
		"antigravity": true,
		"cursor":      true,
		"opencode":    true,
	}
	for id, want := range wantDetected {
		tg, ok := byID[id]
		if !ok {
			t.Fatalf("missing target id %q", id)
		}
		if tg.Detected != want {
			t.Errorf("target %q detected=%v want %v (path=%s)", id, tg.Detected, want, tg.Path)
		}
	}

	if got, want := byID["codex"].Path, filepath.Join(codexHome, "skills", "ssh-remote"); got != want {
		t.Errorf("codex path=%q want %q", got, want)
	}
	if got, want := byID["opencode"].Path, filepath.Join(xdgHome, "opencode", "skills", "ssh-remote"); got != want {
		t.Errorf("opencode path=%q want %q", got, want)
	}
	if got, want := byID["antigravity"].Path, filepath.Join(home, ".gemini", "config", "skills", "ssh-remote"); got != want {
		t.Errorf("antigravity path=%q want %q", got, want)
	}
}

func TestApplyTargetIncrementalAndPreservesCustomFiles(t *testing.T) {
	bundle, err := LoadBundle()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	env := Env{HomeDir: tmp, WorkDir: tmp, GOOS: "darwin"}

	target, err := ResolveCustomTarget(env, filepath.Join(tmp, "my-skills"), bundle)
	if err != nil {
		t.Fatalf("ResolveCustomTarget: %v", err)
	}
	if filepath.Base(target.Path) != "ssh-remote" {
		t.Fatalf("expected auto-appended ssh-remote dir, got %q", target.Path)
	}

	// 1) dry-run 不写入磁盘
	dryRes, err := ApplyTarget(target, bundle, env, true)
	if err != nil {
		t.Fatalf("dry-run ApplyTarget: %v", err)
	}
	if dryRes.Status != "planned" {
		t.Fatalf("dry-run status=%q want planned", dryRes.Status)
	}
	if pathExists(target.Path) {
		t.Fatalf("dry-run should not create directory %s", target.Path)
	}

	// 2) 首次正式安装
	res1, err := ApplyTarget(target, bundle, env, false)
	if err != nil {
		t.Fatalf("first ApplyTarget: %v", err)
	}
	if res1.Status != "installed" {
		t.Fatalf("first status=%q want installed", res1.Status)
	}
	for _, f := range bundle {
		if !pathExists(filepath.Join(target.Path, filepath.FromSlash(f.RelPath))) {
			t.Fatalf("missing installed file %s", f.RelPath)
		}
	}

	// 3) 放入用户自定义文件，重复安装应报 up_to_date 且不删除自定义文件
	customFile := filepath.Join(target.Path, "local-team-rules.md")
	if err := os.WriteFile(customFile, []byte("custom rule"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := ApplyTarget(target, bundle, env, false)
	if err != nil {
		t.Fatalf("second ApplyTarget: %v", err)
	}
	if res2.Status != "up_to_date" {
		t.Fatalf("second status=%q want up_to_date", res2.Status)
	}
	if !pathExists(customFile) {
		t.Fatal("custom user file must not be deleted")
	}

	// 4) 篡改 SKILL.md，再次安装应增量更新并继续保留自定义文件
	skillMD := filepath.Join(target.Path, "SKILL.md")
	if err := os.WriteFile(skillMD, []byte("outdated"), 0o644); err != nil {
		t.Fatal(err)
	}
	res3, err := ApplyTarget(target, bundle, env, false)
	if err != nil {
		t.Fatalf("third ApplyTarget: %v", err)
	}
	if res3.Status != "updated" {
		t.Fatalf("third status=%q want updated", res3.Status)
	}
	updatedCount := 0
	for _, fp := range res3.Files {
		if fp.Path == "SKILL.md" && fp.Action == "update" {
			updatedCount++
		}
	}
	if updatedCount != 1 {
		t.Fatalf("expected SKILL.md action=update, got %+v", res3.Files)
	}
	data, err := os.ReadFile(customFile)
	if err != nil || string(data) != "custom rule" {
		t.Fatalf("custom user file altered or missing: err=%v data=%q", err, string(data))
	}
}

func TestResolveCustomTargetGuardsSensitiveDirs(t *testing.T) {
	bundle, err := LoadBundle()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	env := Env{HomeDir: tmp, WorkDir: tmp, GOOS: "linux"}

	for _, bad := range []string{
		filepath.Join(tmp, ".ssh", "skills"),
		filepath.Join(tmp, "repo", ".git", "skills"),
	} {
		if _, err := ResolveCustomTarget(env, bad, bundle); err == nil {
			t.Errorf("expected error for sensitive destination %q", bad)
		}
	}

	// 已带 ssh-remote 末段时不再重复嵌套
	direct := filepath.Join(tmp, "custom", "ssh-remote")
	tg, err := ResolveCustomTarget(env, direct, bundle)
	if err != nil {
		t.Fatalf("direct target: %v", err)
	}
	if strings.HasSuffix(tg.Path, filepath.Join("ssh-remote", "ssh-remote")) {
		t.Fatalf("should not double-nest ssh-remote: %s", tg.Path)
	}
}

func TestSelectTargetsRejectsUnknownID(t *testing.T) {
	bundle, err := LoadBundle()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	env := Env{HomeDir: tmp, WorkDir: tmp, GOOS: "linux"}
	all := DetectTargets(env, bundle)

	if _, err := SelectTargets(env, all, []string{"nonexistent-agent"}, nil, bundle); err == nil {
		t.Fatal("want error for unknown target id")
	}

	// 去重：重复指定同目标与同路径只返回 1 项
	sel, err := SelectTargets(env, all, []string{"claude,claude"}, []string{filepath.Join(tmp, ".claude", "skills")}, bundle)
	if err != nil {
		t.Fatalf("SelectTargets dedup: %v", err)
	}
	if len(sel) != 1 || sel[0].ID != "claude" {
		t.Fatalf("got %+v want single claude target", sel)
	}
}
