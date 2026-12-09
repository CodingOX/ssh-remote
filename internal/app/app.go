// Package app 实现 hosts/exec/get/put 子命令业务（对齐 Spec §4）。
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/CodingOX/ssh-remote/internal/policy"
	"github.com/CodingOX/ssh-remote/internal/response"
	"github.com/CodingOX/ssh-remote/internal/runner"
	"github.com/CodingOX/ssh-remote/internal/sshconfig"
	"github.com/CodingOX/ssh-remote/internal/version"
)

// Runner 定义 app 依赖的系统 OpenSSH 执行与环境探测接缝。
// 为 nil 时默认使用 runner.SystemRunner；单测可注入内存适配器实现并行确定性验证。
type Runner interface {
	SSHExec(ctx context.Context, opt runner.Options, host, command string) (*runner.ExecResult, error)
	SCPGet(ctx context.Context, opt runner.Options, host, remotePath, localPath string) (*runner.ExecResult, error)
	SCPPut(ctx context.Context, opt runner.Options, host, localPath, remotePath string) (*runner.ExecResult, error)
	EnvStatus(opt runner.Options) runner.EnvStatus
}

// Config 一次 CLI 调用的全局选项。
type Config struct {
	SSHConfig  string
	PolicyPath string
	Timeout    time.Duration // 0 表示用 policy
	Workdir    string
	Policy     *policy.Policy
	Runner     Runner // 为 nil 时默认使用 runner.SystemRunner
}

func (c *Config) runner() Runner {
	if c != nil && c.Runner != nil {
		return c.Runner
	}
	return runner.SystemRunner{}
}

// LoadPolicy 加载策略到 cfg。
func (c *Config) LoadPolicy() error {
	path := c.PolicyPath
	if path == "" {
		path = policy.DefaultPolicyPath()
	}
	p, err := policy.Load(path)
	if err != nil {
		return err
	}
	c.Policy = p
	// 记录实际使用的路径（文件可不存在）
	c.PolicyPath = path
	return nil
}

func (c *Config) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	if c.Policy != nil {
		return time.Duration(c.Policy.CommandTimeoutMs) * time.Millisecond
	}
	return time.Duration(policy.Default().CommandTimeoutMs) * time.Millisecond
}

func (c *Config) runnerOpt() runner.Options {
	maxOut := policy.Default().MaxOutputBytes
	if c.Policy != nil {
		maxOut = c.Policy.MaxOutputBytes
	}
	return runner.Options{
		SSHConfig: c.SSHConfig,
		Timeout:   c.timeout(),
		MaxStdout: maxOut,
		MaxStderr: maxOut,
	}
}

func baseMeta(host string, timeout time.Duration, truncated bool) response.Meta {
	return response.Meta{
		Version:   version.Version,
		Host:      response.HostPtr(host),
		TimeoutMs: timeout.Milliseconds(),
		Truncated: truncated,
	}
}

func fail(action, host, code, msg string, timeout time.Duration, result any) response.Envelope {
	return response.Envelope{
		OK:        false,
		Action:    action,
		Retriable: response.RetriableFor(code, false),
		Error:     &response.ErrorBody{Code: code, Message: msg},
		Meta:      baseMeta(host, timeout, false),
		Result:    response.MustResult(result),
	}
}

func okEnv(action, host string, timeout time.Duration, truncated bool, result any) response.Envelope {
	return response.Envelope{
		OK:        true,
		Action:    action,
		Retriable: response.RetriableFor("", true),
		Error:     nil,
		Meta:      baseMeta(host, timeout, truncated),
		Result:    response.MustResult(result),
	}
}

// lazyRemoteHome 返回单次调用内带缓存的远端 $HOME 惰性解析器（仅当 policy 需要展开 ~/ 时才发 SSH）。
func lazyRemoteHome(ctx context.Context, r Runner, opt runner.Options, host string) policy.HomeResolver {
	var (
		resolved bool
		cached   string
		cacheErr error
	)
	return func() (string, error) {
		if !resolved {
			cached, cacheErr = runner.ResolveRemoteHome(ctx, r.SSHExec, opt, host)
			resolved = true
		}
		return cached, cacheErr
	}
}

// remotePathErrorCode 区分惰性解析远端 $HOME 失败（connect）与策略拒绝（policy_denied）。
func remotePathErrorCode(err error) string {
	var homeErr *policy.HomeResolveError
	if errors.As(err, &homeErr) {
		return response.CodeConnect
	}
	return response.CodePolicyDenied
}

func userHomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func repoRootDir() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

// transferErrorCode 将 runner 中性传输失败分类映射为 CLI 合同错误码。
func transferErrorCode(res *runner.ExecResult) string {
	if res != nil && res.TransferFailure() == runner.TransferFailureRemoteFS {
		return response.CodeRemoteFS
	}
	return response.CodeConnect
}

// parentDirPOSIX 返回远端路径的 POSIX 父目录（保留 ~/ 形式）。
func parentDirPOSIX(remotePath string) string {
	remotePath = strings.ReplaceAll(remotePath, "\\", "/")
	if remotePath == "" {
		return ""
	}
	dir := path.Dir(remotePath)
	if dir == "." {
		return ""
	}
	return dir
}

// ensureRemoteParent 在白名单内为目标路径创建父目录；失败时返回非 nil Envelope。
func ensureRemoteParent(ctx context.Context, c *Config, host, remotePath string, resolveHome policy.HomeResolver) *response.Envelope {
	parent := parentDirPOSIX(remotePath)
	// 根目录或无父目录时无需 mkdir
	if parent == "" || parent == "/" || parent == "~" {
		return nil
	}
	mkdirPath, err := c.Policy.CheckWritePath(parent, resolveHome)
	if err != nil {
		to := c.timeout()
		env := fail("put", host, remotePathErrorCode(err), err.Error(), to, nil)
		return &env
	}
	cmd := fmt.Sprintf("mkdir -p -- %s", runner.ShellQuote(mkdirPath))
	res, err := c.runner().SSHExec(ctx, c.runnerOpt(), host, cmd)
	if err != nil {
		to := c.timeout()
		env := fail("put", host, response.CodeInternal, err.Error(), to, nil)
		return &env
	}
	if res.TimedOut {
		to := c.timeout()
		env := fail("put", host, response.CodeTimeout, "mkdir timed out", to, nil)
		return &env
	}
	if res.ExitCode != 0 {
		to := c.timeout()
		code := transferErrorCode(res)
		env := fail("put", host, code,
			fmt.Sprintf("mkdir failed: %s", strings.TrimSpace(res.Stderr)), to, nil)
		return &env
	}
	return nil
}

// ensureEffectivePolicy 保证 cfg 上有生效策略与 policy_path（文件缺失时用内置默认）。
func (c *Config) ensureEffectivePolicy() (*policy.Policy, string, error) {
	path := c.PolicyPath
	if path == "" {
		path = policy.DefaultPolicyPath()
	}
	if c.Policy == nil {
		p, err := policy.Load(path)
		if err != nil {
			return nil, path, err
		}
		c.Policy = p
	}
	if c.PolicyPath == "" {
		c.PolicyPath = path
	}
	return c.Policy, c.PolicyPath, nil
}

// ShowPolicy 返回当前生效策略快照（不回显密钥；denylist 为完整 pattern 列表）。
func ShowPolicy(c *Config) response.Envelope {
	p, path, err := c.ensureEffectivePolicy()
	if err != nil {
		to := time.Duration(policy.Default().CommandTimeoutMs) * time.Millisecond
		return fail("policy", "", response.CodeInternal, err.Error(), to, nil)
	}
	to := c.timeout()
	return okEnv("policy", "", to, false, p.Snapshot(path))
}

// doctorResult 诊断报告冻结形状（空字段保留键）。
func doctorResult(host string, cfg *Config, entries []sshconfig.HostEntry) map[string]any {
	env := cfg.runner().EnvStatus(cfg.runnerOpt())

	var match *sshconfig.HostEntry
	for i := range entries {
		if entries[i].Host == host {
			match = &entries[i]
			break
		}
	}
	hostFound := match != nil

	result := map[string]any{
		"ssh_binary":  env.SSHBinary,
		"scp_binary":  env.SCPBinary,
		"host_found":  hostFound,
		"hostname":    "",
		"user":        "",
		"port":        "",
		"proxy_jump":  "",
		"policy_ok":   cfg.Policy != nil,
		"mux_enabled": env.MuxEnabled,
	}
	if match != nil {
		result["hostname"] = match.HostName
		result["user"] = match.User
		result["port"] = match.Port
		result["proxy_jump"] = match.ProxyJump
	}
	return result
}

// probeHost 在 host 已配置且本机有 ssh 时执行 `true` 探测连通性。
func probeHost(ctx context.Context, c *Config, host string, result map[string]any) {
	sshOK, _ := result["ssh_binary"].(bool)
	hostFound, _ := result["host_found"].(bool)
	if !hostFound || !sshOK {
		return
	}
	res, err := c.runner().SSHExec(ctx, c.runnerOpt(), host, "true")
	probe := map[string]any{}
	if err != nil {
		probe["probe_ok"] = false
		probe["probe_error_code"] = response.CodeInternal
		probe["message"] = "ssh exec failed"
		result["probe"] = probe
		return
	}
	if res.TimedOut {
		probe["probe_ok"] = false
		probe["probe_error_code"] = response.CodeTimeout
		probe["message"] = "probe timed out"
		result["probe"] = probe
		return
	}
	if res.ConnectErr {
		probe["probe_ok"] = false
		probe["probe_error_code"] = response.CodeConnect
		probe["message"] = "ssh connect failed"
		result["probe"] = probe
		return
	}
	if res.ExitCode != 0 {
		probe["probe_ok"] = false
		probe["probe_error_code"] = response.CodeRemoteExit
		probe["message"] = fmt.Sprintf("remote exit code %d", res.ExitCode)
		result["probe"] = probe
		return
	}
	probe["probe_ok"] = true
	result["probe"] = probe
}

// Doctor 对指定 Host 做非破坏性诊断（不读 IdentityFile、不回显密钥）。
func Doctor(c *Config, host string) response.Envelope {
	to := time.Duration(policy.Default().CommandTimeoutMs) * time.Millisecond
	if c.Policy != nil {
		to = c.timeout()
	}
	if host == "" {
		return fail("doctor", "", response.CodeUsage, "host is required", to, doctorResult("", c, nil))
	}

	configPath := c.SSHConfig
	if configPath == "" {
		configPath = sshconfig.DefaultConfigPath()
	}
	entries, err := sshconfig.ListHostEntries(configPath)
	if err != nil {
		return fail("doctor", host, response.CodeInternal, err.Error(), to, doctorResult(host, c, nil))
	}

	result := doctorResult(host, c, entries)
	if !result["host_found"].(bool) {
		return fail("doctor", host, response.CodeUsage, "host not in ssh config", to, result)
	}

	ctx := context.Background()
	probeHost(ctx, c, host, result)
	return okEnv("doctor", host, to, false, result)
}

// Hosts 列出 Host 别名及其寻址字段（User/HostName/Port/ProxyJump，不探测网络）。
func Hosts(c *Config) response.Envelope {
	to := c.timeout()
	path := c.SSHConfig
	if path == "" {
		path = sshconfig.DefaultConfigPath()
	}
	entries, err := sshconfig.ListHostEntries(path)
	if err != nil {
		return fail("hosts", "", response.CodeInternal, err.Error(), to, nil)
	}
	// 空字段保留键并用空字符串，便于 Agent 稳定解析。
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
	return okEnv("hosts", "", to, false, map[string]any{
		"hosts":       hosts,
		"config_path": path,
	})
}

// Exec 远程执行命令（将 commandParts 按空格拼接后委托给 ExecCommand）。
func Exec(c *Config, host string, commandParts []string) response.Envelope {
	to := c.timeout()
	if host == "" {
		return fail("exec", "", response.CodeUsage, "host is required", to, nil)
	}
	if len(commandParts) == 0 {
		return fail("exec", host, response.CodeUsage, "command is required", to, nil)
	}
	return ExecCommand(c, host, strings.Join(commandParts, " "))
}

// ExecCommand 远程执行单条原始命令字符串（供 --stdin 与 Exec 复用同一策略链路）。
func ExecCommand(c *Config, host, command string) response.Envelope {
	to := c.timeout()
	if host == "" {
		return fail("exec", "", response.CodeUsage, "host is required", to, nil)
	}
	if strings.TrimSpace(command) == "" {
		return fail("exec", host, response.CodeUsage, "command is required", to, nil)
	}
	userCmd := command
	finalCmd := runner.WrapWorkdir(c.Workdir, userCmd)

	if err := c.Policy.CheckExec(userCmd, finalCmd); err != nil {
		return fail("exec", host, response.CodePolicyDenied, err.Error(), to, nil)
	}

	ctx := context.Background()
	res, err := c.runner().SSHExec(ctx, c.runnerOpt(), host, finalCmd)
	if err != nil {
		return fail("exec", host, response.CodeInternal, err.Error(), to, nil)
	}

	var workdir any
	if c.Workdir != "" {
		workdir = c.Workdir
	} else {
		workdir = nil
	}
	result := map[string]any{
		"command":   finalCmd,
		"exit_code": res.ExitCode,
		"stdout":    res.Stdout,
		"stderr":    res.Stderr,
		"workdir":   workdir,
	}

	if res.TimedOut {
		env := fail("exec", host, response.CodeTimeout, "command timed out", to, result)
		env.Meta.Truncated = res.Truncated
		return env
	}
	if res.ConnectErr {
		env := fail("exec", host, response.CodeConnect,
			fmt.Sprintf("ssh connect failed: %s", strings.TrimSpace(res.Stderr)), to, result)
		env.Meta.Truncated = res.Truncated
		return env
	}
	if res.ExitCode != 0 {
		env := fail("exec", host, response.CodeRemoteExit,
			fmt.Sprintf("remote exit code %d", res.ExitCode), to, result)
		env.Meta.Truncated = res.Truncated
		return env
	}
	return okEnv("exec", host, to, res.Truncated, result)
}

// Get 下载远程文件。
func Get(c *Config, host, remotePath, localPath string) response.Envelope {
	to := c.timeout()
	if host == "" || remotePath == "" {
		return fail("get", host, response.CodeUsage, "host and remote-path are required", to, nil)
	}
	if localPath == "" {
		localPath = path.Base(strings.ReplaceAll(remotePath, "\\", "/"))
	}

	homeDir := userHomeDir()
	if err := c.Policy.CheckLocalDest(localPath, homeDir, repoRootDir()); err != nil {
		return fail("get", host, response.CodePolicyDenied, err.Error(), to, nil)
	}

	ctx := context.Background()
	opt := c.runnerOpt()
	r := c.runner()

	// 读路径策略：由 policy 统一本地预检 + 惰性解析远端 $HOME
	if err := c.Policy.CheckReadPath(remotePath, lazyRemoteHome(ctx, r, opt, host)); err != nil {
		return fail("get", host, remotePathErrorCode(err), err.Error(), to, nil)
	}

	// 传输前尽力探测远端大小
	sizeCmd := fmt.Sprintf("stat -c %%s %s 2>/dev/null || stat -f %%z %s 2>/dev/null",
		runner.ShellQuote(remotePath), runner.ShellQuote(remotePath))
	if st, err := r.SSHExec(ctx, opt, host, sizeCmd); err == nil && st.ExitCode == 0 {
		var sz int64
		if _, scanErr := fmt.Sscan(strings.TrimSpace(st.Stdout), &sz); scanErr == nil {
			if sz > c.Policy.MaxFileBytes {
				return fail("get", host, response.CodePolicyDenied,
					fmt.Sprintf("remote file exceeds max_file_bytes (%d > %d)", sz, c.Policy.MaxFileBytes), to, nil)
			}
		}
	}

	// remotePath 含空格时由 runner 经 exec.Command 单 argv 传递，无需 shell 拼接。
	res, err := r.SCPGet(ctx, opt, host, remotePath, localPath)
	if err != nil {
		return fail("get", host, response.CodeInternal, err.Error(), to, nil)
	}
	if res.TimedOut {
		_ = os.Remove(localPath)
		return fail("get", host, response.CodeTimeout, "scp timed out", to, nil)
	}
	if res.ExitCode != 0 {
		_ = os.Remove(localPath)
		code := transferErrorCode(res)
		return fail("get", host, code,
			fmt.Sprintf("scp failed: %s", strings.TrimSpace(res.Stderr)), to, nil)
	}

	fi, err := os.Stat(localPath)
	if err != nil {
		return fail("get", host, response.CodeLocalFS, err.Error(), to, nil)
	}
	if fi.Size() > c.Policy.MaxFileBytes {
		_ = os.Remove(localPath)
		return fail("get", host, response.CodePolicyDenied,
			fmt.Sprintf("downloaded file exceeds max_file_bytes (%d > %d)", fi.Size(), c.Policy.MaxFileBytes), to, nil)
	}

	abs, _ := filepath.Abs(localPath)
	return okEnv("get", host, to, false, map[string]any{
		"remote_path": remotePath,
		"local_path":  abs,
		"bytes":       fi.Size(),
	})
}

// Put 上传本地文件到白名单路径。
func Put(c *Config, host, localPath, remotePath string) response.Envelope {
	to := c.timeout()
	if host == "" || localPath == "" || remotePath == "" {
		return fail("put", host, response.CodeUsage, "host, local-path and remote-path are required", to, nil)
	}
	// 只读策略：拒绝一切写操作，不解析远端路径、不 scp
	if err := c.Policy.CheckReadOnly(); err != nil {
		return fail("put", host, response.CodePolicyDenied, err.Error(), to, nil)
	}

	fi, err := os.Stat(localPath)
	if err != nil {
		return fail("put", host, response.CodeLocalFS, err.Error(), to, nil)
	}
	if !fi.Mode().IsRegular() {
		return fail("put", host, response.CodeLocalFS, "local path is not a regular file", to, nil)
	}
	if fi.Size() > c.Policy.MaxFileBytes {
		return fail("put", host, response.CodePolicyDenied,
			fmt.Sprintf("local file exceeds max_file_bytes (%d > %d)", fi.Size(), c.Policy.MaxFileBytes), to, nil)
	}

	if err := c.Policy.CheckLocalSource(localPath, userHomeDir()); err != nil {
		return fail("put", host, response.CodePolicyDenied, err.Error(), to, nil)
	}

	ctx := context.Background()
	opt := c.runnerOpt()
	r := c.runner()
	resolveHome := lazyRemoteHome(ctx, r, opt, host)

	// 写路径策略：由 policy 统一校验并返回可直接传给 scp 的规范化远端路径
	scpRemote, err := c.Policy.CheckWritePath(remotePath, resolveHome)
	if err != nil {
		return fail("put", host, remotePathErrorCode(err), err.Error(), to, nil)
	}

	if env := ensureRemoteParent(ctx, c, host, remotePath, resolveHome); env != nil {
		return *env
	}

	res, err := r.SCPPut(ctx, opt, host, localPath, scpRemote)
	if err != nil {
		return fail("put", host, response.CodeInternal, err.Error(), to, nil)
	}
	if res.TimedOut {
		return fail("put", host, response.CodeTimeout, "scp timed out", to, nil)
	}
	if res.ExitCode != 0 {
		code := transferErrorCode(res)
		return fail("put", host, code,
			fmt.Sprintf("scp failed: %s", strings.TrimSpace(res.Stderr)), to, nil)
	}

	abs, _ := filepath.Abs(localPath)
	return okEnv("put", host, to, false, map[string]any{
		"remote_path": scpRemote,
		"local_path":  abs,
		"bytes":       fi.Size(),
	})
}
