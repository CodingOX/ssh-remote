package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShellQuote(t *testing.T) {
	if got := ShellQuote("a'b"); got != `'"'"'a'"'"'b'"'"'` && got != `'a'"'"'b'` {
		// 标准形式：'a'"'"'b'
		if got != `'a'"'"'b'` {
			t.Fatalf("got %q", got)
		}
	}
}

func TestWrapWorkdir(t *testing.T) {
	got := WrapWorkdir("/var/log", "tail -n 20 app.log")
	want := "cd -- '/var/log' && tail -n 20 app.log"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if WrapWorkdir("", "true") != "true" {
		t.Fatal("empty workdir")
	}

	// 多行命令须用 POSIX 命令组包裹，避免 cd 失败后后续行仍在错误目录继续执行。
	multi := WrapWorkdir("/var/log", "ls -la\ntail -n 20 app.log")
	wantMulti := "cd -- '/var/log' && {\nls -la\ntail -n 20 app.log\n}"
	if multi != wantMulti {
		t.Fatalf("multiline got %q want %q", multi, wantMulti)
	}
	if runtime.GOOS != "windows" {
		badDir := filepath.Join(t.TempDir(), "does-not-exist")
		wrapped := WrapWorkdir(badDir, "echo first\necho second")
		out, err := exec.Command("sh", "-c", wrapped).CombinedOutput()
		if err == nil {
			t.Fatalf("expected non-zero exit when workdir missing, output=%q", string(out))
		}
		if strings.Contains(string(out), "second") {
			t.Fatalf("second line must not execute after cd failure, output=%q", string(out))
		}
	}
}

func TestSSHBaseArgsIncludesConnectTimeout(t *testing.T) {
	args := sshBaseArgs(Options{})
	if !argsContainPair(args, "-o", "ConnectTimeout=10") {
		t.Fatalf("sshBaseArgs missing ConnectTimeout=10: %v", args)
	}
}

func TestSCPBaseArgsIncludesConnectTimeout(t *testing.T) {
	args := scpBaseArgs(Options{})
	if !argsContainPair(args, "-o", "ConnectTimeout=10") {
		t.Fatalf("scpBaseArgs missing ConnectTimeout=10: %v", args)
	}
}

func TestSSHBaseArgsIncludesControlMux(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	args := sshBaseArgs(Options{})
	if runtime.GOOS == "windows" {
		if argsContainOptionPrefix(args, "ControlMaster=") {
			t.Fatalf("windows sshBaseArgs must omit ControlMaster: %v", args)
		}
		return
	}
	if !argsContainPair(args, "-o", "ControlMaster=auto") {
		t.Fatalf("sshBaseArgs missing ControlMaster=auto: %v", args)
	}
	if !argsContainPair(args, "-o", "ControlPersist=60s") {
		t.Fatalf("sshBaseArgs missing ControlPersist=60s: %v", args)
	}
	wantPath := filepath.Join(cache, "ssh-remote", "cm-%C")
	if !argsContainPair(args, "-o", "ControlPath="+wantPath) {
		t.Fatalf("sshBaseArgs missing ControlPath=%q: %v", wantPath, args)
	}
}

func TestSCPBaseArgsIncludesControlMux(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	args := scpBaseArgs(Options{})
	if runtime.GOOS == "windows" {
		if argsContainOptionPrefix(args, "ControlMaster=") {
			t.Fatalf("windows scpBaseArgs must omit ControlMaster: %v", args)
		}
		return
	}
	if !argsContainPair(args, "-o", "ControlMaster=auto") {
		t.Fatalf("scpBaseArgs missing ControlMaster=auto: %v", args)
	}
	if !argsContainPair(args, "-o", "ControlPersist=60s") {
		t.Fatalf("scpBaseArgs missing ControlPersist=60s: %v", args)
	}
	wantPath := filepath.Join(cache, "ssh-remote", "cm-%C")
	if !argsContainPair(args, "-o", "ControlPath="+wantPath) {
		t.Fatalf("scpBaseArgs missing ControlPath=%q: %v", wantPath, args)
	}
}

func TestControlMuxArgsDisabledOnWindows(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if args := controlMuxArgsForOS(Options{}, "windows"); len(args) != 0 {
		t.Fatalf("controlMuxArgsForOS on windows = %v, want nil", args)
	}
}

func TestSSHBaseArgsDisableMuxExcludesControlMaster(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	args := sshBaseArgs(Options{DisableMux: true})
	if argsContainOptionPrefix(args, "ControlMaster=") {
		t.Fatalf("sshBaseArgs with DisableMux should omit ControlMaster: %v", args)
	}
	if argsContainOptionPrefix(args, "ControlPersist=") {
		t.Fatalf("sshBaseArgs with DisableMux should omit ControlPersist: %v", args)
	}
	if argsContainOptionPrefix(args, "ControlPath=") {
		t.Fatalf("sshBaseArgs with DisableMux should omit ControlPath: %v", args)
	}
	if MuxEnabled(Options{DisableMux: true}) {
		t.Fatal("MuxEnabled with DisableMux should be false")
	}
}

func TestMuxEnabledFalseWhenCacheNotWritable(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CACHE_HOME", blocked)
	if MuxEnabled(Options{}) {
		t.Fatal("MuxEnabled should be false when cache base is not a directory")
	}
}

func TestMuxEnabledTrueWhenCacheWritable(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	want := runtime.GOOS != "windows"
	if got := MuxEnabled(Options{}); got != want {
		t.Fatalf("MuxEnabled() = %v, want %v on %s", got, want, runtime.GOOS)
	}
}

func TestControlPathDirCreatedWith0700(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ControlMaster is disabled on Windows")
	}
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	_ = sshBaseArgs(Options{})

	dir := filepath.Join(cache, "ssh-remote")
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("control path dir not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("control path dir is not a directory")
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("control path dir mode=%o want 0700", info.Mode().Perm())
	}
}

func argsContainPair(args []string, key, val string) bool {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == key && args[i+1] == val {
			return true
		}
	}
	return false
}

func argsContainOptionPrefix(args []string, prefix string) bool {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "-o" && strings.HasPrefix(args[i+1], prefix) {
			return true
		}
	}
	return false
}

func TestLimitedBufferTruncates(t *testing.T) {
	var b limitedBuffer
	b.limit = 5
	_, _ = b.Write([]byte("hello world"))
	if b.String() != "hello" {
		t.Fatalf("buf=%q", b.String())
	}
	if !b.truncated {
		t.Fatal("expected truncated")
	}
}
