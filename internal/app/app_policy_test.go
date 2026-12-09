package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/runner"
)

// Put 到绝对禁止路径时，不得依赖网络（本地策略即拒）。
func TestPutDeniesEtcWithoutNetwork(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "x.txt")
	if err := os.WriteFile(local, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		Policy:  policy.Default(),
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}
	env := Put(cfg, "no-such-host-xyz", local, "/etc/nginx/nginx.conf")
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

// Get ~/.ssh/ 远端路径时即使未解析 remoteHome 也应在策略层拒绝，不得发起 ssh。
func TestGetDeniesRemoteSSHKeyWithoutRemoteHome(t *testing.T) {
	cfg := &Config{
		Policy:  policy.Default(),
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}
	env := Get(cfg, "no-such-host-xyz", "~/.ssh/id_ed25519", "")
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

// Get 本机目标落在 ~/.ssh/ 或含 /.git/ 时策略层即拒，不得发起 ssh。
func TestGetDeniesLocalDestSSHAndGitWithoutNetwork(t *testing.T) {
	cfg := &Config{
		Policy:  policy.Default(),
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}

	t.Run("ssh dest", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
			t.Fatal(err)
		}
		local := filepath.Join(home, ".ssh", "downloaded")
		env := Get(cfg, "no-such-host-xyz", "/tmp/allowed.txt", local)
		if env.OK {
			t.Fatal("expected failure")
		}
		if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
			t.Fatalf("want policy_denied, got %+v", env.Error)
		}
	})

	t.Run("git dest", func(t *testing.T) {
		repo := filepath.Join(t.TempDir(), "repo")
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		local := filepath.Join(repo, ".git", "config")
		env := Get(cfg, "no-such-host-xyz", "/tmp/allowed.txt", local)
		if env.OK {
			t.Fatal("expected failure")
		}
		if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
			t.Fatalf("want policy_denied, got %+v", env.Error)
		}
	})

	t.Run("nested git segment", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "work")
		if err := os.MkdirAll(filepath.Join(work, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		local := filepath.Join(work, ".git", "HEAD")
		env := Get(cfg, "no-such-host-xyz", "/tmp/allowed.txt", local)
		if env.OK {
			t.Fatal("expected failure")
		}
		if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
			t.Fatalf("want policy_denied, got %+v", env.Error)
		}
	})
}

// Put 本机 ~/.ssh/ 源文件时策略层即拒，不得发起 ssh。
func TestPutDeniesLocalSSHKeySourceWithoutNetwork(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(home, ".ssh", "id_ed25519")
	if err := os.WriteFile(local, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		Policy:  policy.Default(),
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}
	env := Put(cfg, "no-such-host-xyz", local, "/tmp/x.txt")
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

// Get /etc/shadow 时策略层即拒，不得发起 ssh。
func TestGetDeniesEtcShadowWithoutNetwork(t *testing.T) {
	cfg := &Config{
		Policy:  policy.Default(),
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}
	env := Get(cfg, "no-such-host-xyz", "/etc/shadow", "")
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

// Get 绝对路径 /.ssh/ 时即使未解析 remoteHome 也应在策略层拒绝，不得发起 ssh。
func TestGetDeniesAbsoluteSSHPathWithoutNetwork(t *testing.T) {
	cfg := &Config{
		Policy:  policy.Default(),
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}
	env := Get(cfg, "no-such-host-xyz", "/home/deploy/.ssh/id_ed25519", "")
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

func TestExecDeniesBlacklistWithoutNetwork(t *testing.T) {
	cfg := &Config{
		Policy:  policy.Default(),
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}
	env := Exec(cfg, "no-such-host-xyz", []string{"rm", "-rf", "/"})
	if env.OK {
		t.Fatal("expected failure")
	}
	if env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("want policy_denied, got %+v", env.Error)
	}
}

// read_denylist=[] 时放行非 .ssh 下的 ~/authorized_keys（消除旧 denyRemoteReadWithoutHome 漂移），
// 而 ~/.ssh/authorized_keys 仍由硬编码 /.ssh/ 安全网零网络拒绝。
func TestGetEmptyReadDenylistRespectsPolicyWithoutDrift(t *testing.T) {
	t.Parallel()
	p := policy.Default()
	p.ReadDenylist = []string{}

	t.Run("allows non-.ssh ~/authorized_keys", func(t *testing.T) {
		t.Parallel()
		dest := filepath.Join(t.TempDir(), "authorized_keys")
		cfg := &Config{
			Policy:  p,
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					if command == runner.RemoteHomeCmd {
						return &runner.ExecResult{ExitCode: 0, Stdout: "/home/deploy\n"}, nil
					}
					return &runner.ExecResult{ExitCode: 0, Stdout: "3\n"}, nil
				},
				scpGet: func(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error) {
					if err := os.WriteFile(localPath, []byte("ok\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					return &runner.ExecResult{ExitCode: 0}, nil
				},
			},
		}
		env := Get(cfg, "prod-api", "~/authorized_keys", dest)
		if !env.OK {
			t.Fatalf("expected allow ~/authorized_keys when read_denylist=[], got %+v", env.Error)
		}
	})

	t.Run("still denies ~/.ssh/authorized_keys without network", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Policy:  p,
			Timeout: 2 * time.Second,
			Runner:  &fakeRunner{t: t}, // 不得发起任何 SSH
		}
		env := Get(cfg, "prod-api", "~/.ssh/authorized_keys", filepath.Join(t.TempDir(), "out"))
		if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
			t.Fatalf("want policy_denied, got ok=%v err=%+v", env.OK, env.Error)
		}
	})
}

// 自定义 ~/ 禁读项与 ~/ 路径穿越在 Get / Put 中均应零 SSH 往返本地拒掉。
func TestGetAndPutPrecheckTildeDenylistAndTraversalWithoutNetwork(t *testing.T) {
	t.Parallel()

	p := policy.Default()
	p.ReadDenylist = append(p.ReadDenylist, "~/secrets/")
	cfg := &Config{
		Policy:  p,
		Timeout: 2 * time.Second,
		Runner:  &fakeRunner{t: t},
	}

	for _, remote := range []string{"~/secrets/db.env", "~/a/../.ssh/id_rsa"} {
		env := Get(cfg, "prod-api", remote, filepath.Join(t.TempDir(), "out"))
		if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
			t.Fatalf("Get(%q): want policy_denied without SSH, got ok=%v err=%+v", remote, env.OK, env.Error)
		}
	}

	local := filepath.Join(t.TempDir(), "x.sh")
	if err := os.WriteFile(local, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Put(cfg, "prod-api", local, "~/../etc/passwd")
	if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
		t.Fatalf("Put(~/../etc/passwd): want policy_denied without SSH, got ok=%v err=%+v", env.OK, env.Error)
	}
}

// 惰性解析远端 $HOME 失败时映射为 connect（可重试），而非 policy_denied；Put 同一调用最多解析一次 $HOME。
func TestLazyRemoteHomeErrorMappingAndMemoization(t *testing.T) {
	t.Parallel()

	failingRunner := func(t *testing.T) *fakeRunner {
		return &fakeRunner{
			t: t,
			sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
				if command == runner.RemoteHomeCmd {
					return &runner.ExecResult{ExitCode: 255, Stderr: "Connection refused", ConnectErr: true}, nil
				}
				t.Fatalf("unexpected command %q", command)
				return nil, nil
			},
		}
	}

	t.Run("get home resolve failure maps to connect", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{Policy: policy.Default(), Timeout: 2 * time.Second, Runner: failingRunner(t)}
		env := Get(cfg, "prod-api", "~/logs/app.log", filepath.Join(t.TempDir(), "app.log"))
		if env.OK || env.Error == nil || env.Error.Code != response.CodeConnect || !env.Retriable {
			t.Fatalf("want retriable connect, got ok=%v retriable=%v err=%+v", env.OK, env.Retriable, env.Error)
		}
	})

	t.Run("put home resolve failure maps to connect", func(t *testing.T) {
		t.Parallel()
		local := filepath.Join(t.TempDir(), "x.sh")
		if err := os.WriteFile(local, []byte("hi"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := &Config{Policy: policy.Default(), Timeout: 2 * time.Second, Runner: failingRunner(t)}
		env := Put(cfg, "prod-api", local, "~/agent-drop/x.sh")
		if env.OK || env.Error == nil || env.Error.Code != response.CodeConnect || !env.Retriable {
			t.Fatalf("want retriable connect, got ok=%v retriable=%v err=%+v", env.OK, env.Retriable, env.Error)
		}
	})

	t.Run("put tilde resolves remote home only once for target and parent", func(t *testing.T) {
		t.Parallel()
		local := filepath.Join(t.TempDir(), "x.sh")
		if err := os.WriteFile(local, []byte("hi"), 0o600); err != nil {
			t.Fatal(err)
		}
		homeCalls := 0
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					if command == runner.RemoteHomeCmd {
						homeCalls++
						return &runner.ExecResult{ExitCode: 0, Stdout: "/home/deploy\n"}, nil
					}
					return &runner.ExecResult{ExitCode: 0}, nil
				},
				scpPut: func(ctx context.Context, opt runner.Options, host, localPath, remotePath string) (*runner.ExecResult, error) {
					return &runner.ExecResult{ExitCode: 0}, nil
				},
			},
		}
		env := Put(cfg, "prod-api", local, "~/agent-drop/sub/x.sh")
		if !env.OK {
			t.Fatalf("expected ok, got %+v", env.Error)
		}
		if homeCalls != 1 {
			t.Fatalf("RemoteHomeCmd calls=%d, want 1", homeCalls)
		}
	})
}
