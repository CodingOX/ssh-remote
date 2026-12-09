package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/runner"
)

func TestExecPublicOutcomes(t *testing.T) {
	t.Parallel()

	t.Run("success with workdir and truncated flag", func(t *testing.T) {
		t.Parallel()
		var gotHost, gotCmd string
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 5 * time.Second,
			Workdir: "/var/log",
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					gotHost, gotCmd = host, command
					return &runner.ExecResult{
						ExitCode:  0,
						Stdout:    "line1\n",
						Stderr:    "warn\n",
						Truncated: true,
					}, nil
				},
			},
		}

		env := ExecCommand(cfg, "prod-api", "tail -n 1 app.log")
		if !env.OK {
			t.Fatalf("expected ok, got %+v", env.Error)
		}
		if env.Retriable {
			t.Fatal("ok envelope must not be retriable")
		}
		if !env.Meta.Truncated {
			t.Fatal("expected meta.truncated=true")
		}
		if gotHost != "prod-api" || gotCmd != "cd -- '/var/log' && tail -n 1 app.log" {
			t.Fatalf("unexpected ssh call: host=%q cmd=%q", gotHost, gotCmd)
		}

		var res struct {
			Command  string  `json:"command"`
			ExitCode int     `json:"exit_code"`
			Stdout   string  `json:"stdout"`
			Stderr   string  `json:"stderr"`
			Workdir  *string `json:"workdir"`
		}
		if err := json.Unmarshal(env.Result, &res); err != nil {
			t.Fatal(err)
		}
		if res.ExitCode != 0 || res.Stdout != "line1\n" || res.Stderr != "warn\n" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if res.Workdir == nil || *res.Workdir != "/var/log" {
			t.Fatalf("workdir=%v want /var/log", res.Workdir)
		}
	})

	t.Run("timeout preserves truncated and marks retriable", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					return &runner.ExecResult{
						ExitCode:  -1,
						Stdout:    "partial",
						TimedOut:  true,
						Truncated: true,
					}, nil
				},
			},
		}
		env := ExecCommand(cfg, "prod-api", "sleep 99")
		if env.OK || env.Error == nil || env.Error.Code != response.CodeTimeout {
			t.Fatalf("want timeout, got ok=%v err=%+v", env.OK, env.Error)
		}
		if !env.Retriable || !env.Meta.Truncated {
			t.Fatalf("want retriable=true truncated=true, got retriable=%v truncated=%v", env.Retriable, env.Meta.Truncated)
		}
	})

	t.Run("connect error relies on ConnectErr without exit 255 leakage", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					return &runner.ExecResult{
						ExitCode:   1, // 故意非 255，验证 app 不再依赖 OpenSSH 魔数 255
						Stderr:     "ssh: connect to host 10.0.0.1: Connection refused",
						ConnectErr: true,
						Truncated:  true,
					}, nil
				},
			},
		}
		env := ExecCommand(cfg, "prod-api", "uptime")
		if env.OK || env.Error == nil || env.Error.Code != response.CodeConnect {
			t.Fatalf("want connect, got ok=%v err=%+v", env.OK, env.Error)
		}
		if !env.Retriable || !env.Meta.Truncated {
			t.Fatalf("want retriable=true truncated=true, got retriable=%v truncated=%v", env.Retriable, env.Meta.Truncated)
		}
	})

	t.Run("remote non-zero exit preserves output and non-retriable", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					return &runner.ExecResult{
						ExitCode:  2,
						Stderr:    "grep: no match",
						Truncated: true,
					}, nil
				},
			},
		}
		env := ExecCommand(cfg, "prod-api", "grep nope /etc/hosts")
		if env.OK || env.Error == nil || env.Error.Code != response.CodeRemoteExit {
			t.Fatalf("want remote_exit, got ok=%v err=%+v", env.OK, env.Error)
		}
		if env.Retriable || !env.Meta.Truncated {
			t.Fatalf("want retriable=false truncated=true, got retriable=%v truncated=%v", env.Retriable, env.Meta.Truncated)
		}
	})

	t.Run("runner start failure returns internal", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					return nil, errors.New("exec ssh failed")
				},
			},
		}
		env := ExecCommand(cfg, "prod-api", "uptime")
		if env.OK || env.Error == nil || env.Error.Code != response.CodeInternal {
			t.Fatalf("want internal, got ok=%v err=%+v", env.OK, env.Error)
		}
		if env.Retriable {
			t.Fatal("internal error must not be retriable")
		}
	})
}

func TestGetPublicOutcomes(t *testing.T) {
	t.Parallel()

	t.Run("remote stat oversize denies before scp", func(t *testing.T) {
		t.Parallel()
		p := policy.Default()
		p.MaxFileBytes = 100
		dest := filepath.Join(t.TempDir(), "big.log")

		cfg := &Config{
			Policy:  p,
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					return &runner.ExecResult{ExitCode: 0, Stdout: "256\n"}, nil
				},
				// scpGet 故意留空：命中大小限制时不得触发 SCPGet
			},
		}
		env := Get(cfg, "prod-api", "/var/log/big.log", dest)
		if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
			t.Fatalf("want policy_denied, got ok=%v err=%+v", env.OK, env.Error)
		}
	})

	t.Run("download succeeds and resolves tilde home via SSHExec", func(t *testing.T) {
		t.Parallel()
		dest := filepath.Join(t.TempDir(), "app.log")
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					if command == runner.RemoteHomeCmd {
						return &runner.ExecResult{ExitCode: 0, Stdout: "/home/deploy\n"}, nil
					}
					return &runner.ExecResult{ExitCode: 0, Stdout: "5\n"}, nil
				},
				scpGet: func(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error) {
					if err := os.WriteFile(localPath, []byte("hello"), 0o600); err != nil {
						t.Fatal(err)
					}
					return &runner.ExecResult{ExitCode: 0}, nil
				},
			},
		}
		env := Get(cfg, "prod-api", "~/logs/app.log", dest)
		if !env.OK {
			t.Fatalf("expected ok, got %+v", env.Error)
		}
		var res struct {
			RemotePath string `json:"remote_path"`
			LocalPath  string `json:"local_path"`
			Bytes      int64  `json:"bytes"`
		}
		if err := json.Unmarshal(env.Result, &res); err != nil {
			t.Fatal(err)
		}
		if res.RemotePath != "~/logs/app.log" || res.Bytes != 5 {
			t.Fatalf("unexpected get result: %+v", res)
		}
	})

	t.Run("scp timeout removes partial local file", func(t *testing.T) {
		t.Parallel()
		dest := filepath.Join(t.TempDir(), "partial.log")
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					return &runner.ExecResult{ExitCode: 1}, nil // stat 不可用，继续 scp
				},
				scpGet: func(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error) {
					_ = os.WriteFile(localPath, []byte("partial"), 0o600)
					return &runner.ExecResult{ExitCode: -1, TimedOut: true}, nil
				},
			},
		}
		env := Get(cfg, "prod-api", "/var/log/a.log", dest)
		if env.OK || env.Error == nil || env.Error.Code != response.CodeTimeout || !env.Retriable {
			t.Fatalf("want retriable timeout, got ok=%v retriable=%v err=%+v", env.OK, env.Retriable, env.Error)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("partial local file must be removed on timeout, stat err=%v", err)
		}
	})

	t.Run("scp remote_fs and connect errors remove partial file with right retriable", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name          string
			stderr        string
			wantCode      string
			wantRetriable bool
		}{
			{"remote_fs", "scp: /var/log/a.log: Permission denied", response.CodeRemoteFS, false},
			{"connect", "ssh: connect to host 10.0.0.1 port 22: Connection refused", response.CodeConnect, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				dest := filepath.Join(t.TempDir(), "out.log")
				cfg := &Config{
					Policy:  policy.Default(),
					Timeout: 2 * time.Second,
					Runner: &fakeRunner{
						t: t,
						sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
							return &runner.ExecResult{ExitCode: 1}, nil
						},
						scpGet: func(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error) {
							_ = os.WriteFile(localPath, []byte("partial"), 0o600)
							return &runner.ExecResult{ExitCode: 1, Stderr: tc.stderr}, nil
						},
					},
				}
				env := Get(cfg, "prod-api", "/var/log/a.log", dest)
				if env.OK || env.Error == nil || env.Error.Code != tc.wantCode {
					t.Fatalf("want %s, got ok=%v err=%+v", tc.wantCode, env.OK, env.Error)
				}
				if env.Retriable != tc.wantRetriable {
					t.Fatalf("retriable=%v want %v", env.Retriable, tc.wantRetriable)
				}
				if _, err := os.Stat(dest); !os.IsNotExist(err) {
					t.Fatalf("partial local file must be removed on failure, stat err=%v", err)
				}
			})
		}
	})

	t.Run("post-download oversize deletes local file and denies", func(t *testing.T) {
		t.Parallel()
		p := policy.Default()
		p.MaxFileBytes = 4
		dest := filepath.Join(t.TempDir(), "too-big.log")
		cfg := &Config{
			Policy:  p,
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					return &runner.ExecResult{ExitCode: 1}, nil // 模拟 stat 失败，走到下载后兜底校验
				},
				scpGet: func(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error) {
					if err := os.WriteFile(localPath, []byte("1234567890"), 0o600); err != nil {
						t.Fatal(err)
					}
					return &runner.ExecResult{ExitCode: 0}, nil
				},
			},
		}
		env := Get(cfg, "prod-api", "/var/log/a.log", dest)
		if env.OK || env.Error == nil || env.Error.Code != response.CodePolicyDenied {
			t.Fatalf("want policy_denied, got ok=%v err=%+v", env.OK, env.Error)
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("oversized downloaded file must be deleted, stat err=%v", err)
		}
	})
}

func TestPutHomeExpansionAndTransferErrors(t *testing.T) {
	t.Parallel()

	t.Run("expands tilde via SSHExec then mkdir and scp", func(t *testing.T) {
		t.Parallel()
		local := filepath.Join(t.TempDir(), "fix.sh")
		if err := os.WriteFile(local, []byte("echo ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var gotMkdir, gotSCPDst string
		cfg := &Config{
			Policy:  policy.Default(),
			Timeout: 2 * time.Second,
			Runner: &fakeRunner{
				t: t,
				sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
					if command == runner.RemoteHomeCmd {
						return &runner.ExecResult{ExitCode: 0, Stdout: "/home/deploy\n"}, nil
					}
					gotMkdir = command
					return &runner.ExecResult{ExitCode: 0}, nil
				},
				scpPut: func(ctx context.Context, opt runner.Options, host, localPath, remotePath string) (*runner.ExecResult, error) {
					gotSCPDst = remotePath
					return &runner.ExecResult{ExitCode: 0}, nil
				},
			},
		}
		env := Put(cfg, "prod-api", local, "~/agent-drop/sub/fix.sh")
		if !env.OK {
			t.Fatalf("expected ok, got %+v", env.Error)
		}
		if want := "mkdir -p -- " + runner.ShellQuote("/home/deploy/agent-drop/sub"); gotMkdir != want {
			t.Fatalf("mkdir=%q want %q", gotMkdir, want)
		}
		if gotSCPDst != "/home/deploy/agent-drop/sub/fix.sh" {
			t.Fatalf("scp remote=%q want /home/deploy/agent-drop/sub/fix.sh", gotSCPDst)
		}
	})

	t.Run("classifies scp transfer errors and timeout", func(t *testing.T) {
		t.Parallel()
		local := filepath.Join(t.TempDir(), "fix.sh")
		if err := os.WriteFile(local, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name          string
			scpRes        *runner.ExecResult
			wantCode      string
			wantRetriable bool
		}{
			{"remote_fs", &runner.ExecResult{ExitCode: 1, Stderr: "scp: /tmp/fix.sh: Permission denied"}, response.CodeRemoteFS, false},
			{"connect", &runner.ExecResult{ExitCode: 1, Stderr: "Connection refused"}, response.CodeConnect, true},
			{"timeout", &runner.ExecResult{ExitCode: -1, TimedOut: true}, response.CodeTimeout, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				cfg := &Config{
					Policy:  policy.Default(),
					Timeout: 2 * time.Second,
					Runner: &fakeRunner{
						t: t,
						sshExec: func(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error) {
							return &runner.ExecResult{ExitCode: 0}, nil
						},
						scpPut: func(ctx context.Context, opt runner.Options, host, localPath, remotePath string) (*runner.ExecResult, error) {
							return tc.scpRes, nil
						},
					},
				}
				env := Put(cfg, "prod-api", local, "/tmp/fix.sh")
				if env.OK || env.Error == nil || env.Error.Code != tc.wantCode {
					t.Fatalf("want %s, got ok=%v err=%+v", tc.wantCode, env.OK, env.Error)
				}
				if env.Retriable != tc.wantRetriable {
					t.Fatalf("retriable=%v want %v", env.Retriable, tc.wantRetriable)
				}
			})
		}
	})
}
