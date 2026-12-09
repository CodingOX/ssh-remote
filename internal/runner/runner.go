// Package runner 封装系统 ssh/scp 子进程调用（非交互、超时、截断）。
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Options 一次远程调用选项。
type Options struct {
	SSHConfig string // -F 路径，空则系统默认
	Timeout   time.Duration
	// MaxStdout / MaxStderr 各自字节上限（Spec：分别上限）
	MaxStdout int
	MaxStderr int
	// DisableMux 为 true 时不传 ControlMaster 等复用参数（单测/显式回退）。
	DisableMux bool
}

// EnvStatus 描述本机系统 OpenSSH 工具链与连接复用（ControlMaster）可用性。
type EnvStatus struct {
	SSHBinary  bool
	SCPBinary  bool
	MuxEnabled bool
}

// TransferFailure 描述 scp 或远端目录准备非零退出时的中性错误分类（不耦合上层 JSON 错误码）。
type TransferFailure string

const (
	TransferFailureNone     TransferFailure = ""
	TransferFailureConnect  TransferFailure = "connect"
	TransferFailureRemoteFS TransferFailure = "remote_fs"
)

// ExecResult 远程命令结果。
type ExecResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Truncated bool
	// TimedOut 是否因超时被杀
	TimedOut bool
	// ConnectErr 是否为 OpenSSH 连接/传输握手失败（例如 ssh 退出码 255）
	ConnectErr bool
}

// TransferFailure 基于退出码与 stderr 将传输/远端目录失败归类为连接错误或远端文件系统错误。
func (r *ExecResult) TransferFailure() TransferFailure {
	if r == nil {
		return TransferFailureNone
	}
	return ClassifyTransferFailure(r.ExitCode, r.Stderr)
}

// ClassifyTransferFailure 根据 scp/ssh 非零退出时的 stderr 区分连接失败与远端文件系统失败。
// 无路径上下文的 Permission denied（认证失败）归为 connect；带 scp:/mkdir: 路径上下文的归为 remote_fs。
func ClassifyTransferFailure(exitCode int, stderr string) TransferFailure {
	if exitCode == 0 {
		return TransferFailureNone
	}
	if isConnectStderr(stderr) {
		return TransferFailureConnect
	}
	if isRemoteFSStderr(stderr) {
		return TransferFailureRemoteFS
	}
	return TransferFailureConnect
}

func isConnectStderr(stderr string) bool {
	return strings.Contains(stderr, "Connection refused") ||
		strings.Contains(stderr, "Could not resolve") ||
		strings.Contains(stderr, "Host key verification failed") ||
		strings.Contains(stderr, "Network is unreachable") ||
		strings.Contains(stderr, "Permission denied (publickey") ||
		strings.Contains(stderr, "Permission denied, please try again")
}

func isRemoteFSStderr(stderr string) bool {
	if strings.Contains(stderr, "No such file") ||
		strings.Contains(stderr, "not a regular file") ||
		strings.Contains(stderr, "Is a directory") {
		return true
	}
	// 带路径上下文的权限错误（scp: <path>: Permission denied / mkdir: ... Permission denied）
	if strings.Contains(stderr, "Permission denied") &&
		(strings.Contains(stderr, "scp:") || strings.Contains(stderr, "mkdir:")) {
		return true
	}
	return false
}

// SystemRunner 调用本机系统 OpenSSH（ssh/scp）的默认生产适配器。
type SystemRunner struct{}

// SSHExec 通过系统 ssh 执行单条远端命令。
func (SystemRunner) SSHExec(ctx context.Context, opt Options, host, command string) (*ExecResult, error) {
	return SSHExec(ctx, opt, host, command)
}

// SCPGet 通过系统 scp 下载远端普通文件。
func (SystemRunner) SCPGet(ctx context.Context, opt Options, host, remotePath, localPath string) (*ExecResult, error) {
	return SCPGet(ctx, opt, host, remotePath, localPath)
}

// SCPPut 通过系统 scp 上传本机普通文件。
func (SystemRunner) SCPPut(ctx context.Context, opt Options, host, localPath, remotePath string) (*ExecResult, error) {
	return SCPPut(ctx, opt, host, localPath, remotePath)
}

// EnvStatus 探测本机 ssh/scp 二进制与生效选项下的连接复用状态。
func (SystemRunner) EnvStatus(opt Options) EnvStatus {
	sshPath, _ := exec.LookPath("ssh")
	scpPath, _ := exec.LookPath("scp")
	return EnvStatus{
		SSHBinary:  sshPath != "",
		SCPBinary:  scpPath != "",
		MuxEnabled: MuxEnabled(opt),
	}
}

// SSHExec 执行：ssh [opts] host -- command
// command 为已拼好的远端 shell 命令字符串。
//
// 连接复用由 OpenSSH ControlMaster=auto 负责：control socket 损坏时会自动新建连接，
// runner 层不做额外重试；上层若需可设 Options.DisableMux 强制单次握手。
func SSHExec(ctx context.Context, opt Options, host, command string) (*ExecResult, error) {
	if host == "" {
		return nil, fmt.Errorf("host is empty")
	}
	args := sshBaseArgs(opt)
	args = append(args, host, "--", command)
	return runCaptured(ctx, opt, "ssh", args)
}

// RemoteHomeCmd 读取远端 $HOME 的单条非交互命令。
const RemoteHomeCmd = `printf %s "$HOME"`

// ResolveRemoteHome 通过给定的 SSHExec 函数解析远端 $HOME，供 app 接缝与包级 RemoteHome 复用。
func ResolveRemoteHome(
	ctx context.Context,
	execFn func(context.Context, Options, string, string) (*ExecResult, error),
	opt Options,
	host string,
) (string, error) {
	res, err := execFn(ctx, opt, host, RemoteHomeCmd)
	if err != nil {
		return "", err
	}
	if res.TimedOut {
		return "", fmt.Errorf("timeout resolving remote home")
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("resolve remote home failed: %s", res.Stderr)
	}
	home := strings.TrimSpace(res.Stdout)
	if home == "" {
		return "", fmt.Errorf("empty remote home")
	}
	return home, nil
}

// RemoteHome 通过 ssh 读取远端 $HOME。
func RemoteHome(ctx context.Context, opt Options, host string) (string, error) {
	return ResolveRemoteHome(ctx, SSHExec, opt, host)
}

// SCPGet 下载：scp [opts] host:remote local
func SCPGet(ctx context.Context, opt Options, host, remotePath, localPath string) (*ExecResult, error) {
	args := scpBaseArgs(opt)
	src := fmt.Sprintf("%s:%s", host, remotePath)
	args = append(args, src, localPath)
	return runCaptured(ctx, opt, "scp", args)
}

// SCPPut 上传：scp [opts] local host:remote
func SCPPut(ctx context.Context, opt Options, host, localPath, remotePath string) (*ExecResult, error) {
	args := scpBaseArgs(opt)
	dst := fmt.Sprintf("%s:%s", host, remotePath)
	args = append(args, localPath, dst)
	return runCaptured(ctx, opt, "scp", args)
}

// openSSHBaseArgs 拼装 ssh 与 scp 共用的非交互、主机密钥、握手超时、连接复用与 -F 参数。
// modeFlag 区分具体工具特有开关（ssh 为 -T 禁用伪终端，scp 为 -q 静默进度条）。
func openSSHBaseArgs(opt Options, modeFlag string) []string {
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=10",
		modeFlag,
	}
	args = append(args, controlMuxArgs(opt)...)
	if opt.SSHConfig != "" {
		args = append(args, "-F", opt.SSHConfig)
	}
	return args
}

func sshBaseArgs(opt Options) []string {
	return openSSHBaseArgs(opt, "-T")
}

func scpBaseArgs(opt Options) []string {
	// scp 通过 -o 传给底层 ssh，-q 关闭进度条避免污染 stderr
	return openSSHBaseArgs(opt, "-q")
}

// MuxEnabled 报告本次调用是否实际带上 ControlMaster 参数（目录不可写或 DisableMux 时为 false）。
func MuxEnabled(opt Options) bool {
	return len(controlMuxArgs(opt)) > 0
}

// controlMuxArgs 返回 OpenSSH 连接复用参数；Windows、目录不可写或 DisableMux 时省略（回退单次握手）。
func controlMuxArgs(opt Options) []string {
	return controlMuxArgsForOS(opt, runtime.GOOS)
}

// controlMuxArgsForOS 按目标平台构造连接复用参数（独立抽出以便跨平台单测验证）。
func controlMuxArgsForOS(opt Options, goos string) []string {
	// Windows 原生 OpenSSH（Win32-OpenSSH）不支持 Unix domain socket 的 ControlMaster，
	// 强行传入会导致连接失败，因此自动禁用并回退为单次握手。
	if opt.DisableMux || goos == "windows" {
		return nil
	}
	dir, err := controlPathDir()
	if err != nil {
		return nil
	}
	if err := ensureControlDir(dir); err != nil {
		return nil
	}
	path := filepath.Join(dir, "cm-%C")
	return []string{
		"-o", "ControlMaster=auto",
		"-o", "ControlPersist=60s",
		"-o", "ControlPath=" + path,
	}
}

func controlPathDir() (string, error) {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		var err error
		base, err = os.UserCacheDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(base, "ssh-remote"), nil
}

// ensureControlDir 确保连接复用 socket 目录存在且可写；使用唯一临时文件探测，避免多进程并发互删产生竞态。
func ensureControlDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

func runCaptured(ctx context.Context, opt Options, bin string, args []string) (*ExecResult, error) {
	if opt.Timeout <= 0 {
		opt.Timeout = 60 * time.Second
	}
	if opt.MaxStdout <= 0 {
		opt.MaxStdout = 1 << 20
	}
	if opt.MaxStderr <= 0 {
		opt.MaxStderr = 1 << 20
	}

	cctx, cancel := context.WithTimeout(ctx, opt.Timeout)
	defer cancel()

	// 仅允许静态二进制名，避免可变 command 注入（ssh / scp）
	var cmd *exec.Cmd
	switch bin {
	case "ssh":
		cmd = exec.CommandContext(cctx, "ssh", args...)
	case "scp":
		cmd = exec.CommandContext(cctx, "scp", args...)
	default:
		return nil, fmt.Errorf("unsupported binary: %s", bin)
	}
	var stdoutBuf, stderrBuf limitedBuffer
	stdoutBuf.limit = opt.MaxStdout
	stderrBuf.limit = opt.MaxStderr
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	setProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	pgid := processGroupID(cmd)
	go func() {
		<-cctx.Done()
		if cctx.Err() == context.DeadlineExceeded {
			killByPGID(pgid, cmd)
		}
	}()

	err := cmd.Wait()
	res := &ExecResult{
		Stdout:    stdoutBuf.String(),
		Stderr:    stderrBuf.String(),
		Truncated: stdoutBuf.truncated || stderrBuf.truncated,
	}

	if cctx.Err() == context.DeadlineExceeded {
		killByPGID(pgid, cmd)
		res.TimedOut = true
		res.ConnectErr = true
		res.ExitCode = -1
		return res, nil
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			res.ExitCode = ee.ExitCode()
			// ssh 自身连接失败常见 255
			if bin == "ssh" && res.ExitCode == 255 {
				res.ConnectErr = true
			}
			if bin == "scp" && res.ExitCode != 0 {
				// 仅在 stderr 指向连接/认证问题时标记 ConnectErr，区分于远端路径权限/缺失
				res.ConnectErr = ClassifyTransferFailure(res.ExitCode, res.Stderr) == TransferFailureConnect
			}
			return res, nil
		}
		return res, err
	}
	res.ExitCode = 0
	return res, nil
}

// limitedBuffer 截断写入，避免撑爆内存与 Agent 上下文。
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.limit <= 0 {
		return l.buf.Write(p)
	}
	remain := l.limit - l.buf.Len()
	if remain <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if len(p) > remain {
		_, _ = l.buf.Write(p[:remain])
		l.truncated = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}

// ShellQuote 对远端路径/workdir 做单引号包裹，防止注入。
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// WrapWorkdir 生成：cd -- <dir> && <cmd>。
// 若命令含换行，用 POSIX 命令组 `{ ... }` 包裹，避免 cd 失败后后续行仍在错误目录执行。
func WrapWorkdir(workdir, command string) string {
	if workdir == "" {
		return command
	}
	if strings.ContainsAny(command, "\r\n") {
		return "cd -- " + ShellQuote(workdir) + " && {\n" + command + "\n}"
	}
	return "cd -- " + ShellQuote(workdir) + " && " + command
}
