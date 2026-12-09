// Package response 定义 CLI 统一 JSON 合同与进程退出码（见 Spec §5–§6）。
package response

import (
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/CodingOX/ssh-remote/internal/version"
)

// 进程退出码（Spec §6）
const (
	ExitOK       = 0
	ExitUsage    = 1 // usage / local_fs
	ExitPolicy   = 2 // policy_denied
	ExitRemote   = 3 // remote_exit
	ExitConnect  = 4 // connect / timeout
	ExitInternal = 5 // internal
	ExitRemoteFS = 6 // remote_fs
)

// 机器可读错误码（Spec §5.4）
const (
	CodeUsage        = "usage"
	CodePolicyDenied = "policy_denied"
	CodeRemoteExit   = "remote_exit"
	CodeConnect      = "connect"
	CodeTimeout      = "timeout"
	CodeLocalFS      = "local_fs"
	CodeRemoteFS     = "remote_fs"
	CodeInternal     = "internal"
)

// ErrorBody 失败时的 error 对象。
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Meta 运行元数据。
type Meta struct {
	Version   string  `json:"version"`
	Host      *string `json:"host"` // hosts 子命令为 null
	TimeoutMs int64   `json:"timeout_ms"`
	Truncated bool    `json:"truncated,omitempty"`
}

// Envelope 每次调用 stdout 输出的唯一 JSON 对象。
type Envelope struct {
	OK        bool            `json:"ok"`
	Action    string          `json:"action"`
	Retriable bool            `json:"retriable"`
	Error     *ErrorBody      `json:"error"`
	Meta      Meta            `json:"meta"`
	Result    json.RawMessage `json:"result"`
}

// ExitForCode 将 error.code 映射为进程退出码。
func ExitForCode(code string) int {
	switch code {
	case "":
		return ExitOK
	case CodeUsage, CodeLocalFS:
		return ExitUsage
	case CodePolicyDenied:
		return ExitPolicy
	case CodeRemoteExit:
		return ExitRemote
	case CodeRemoteFS:
		return ExitRemoteFS
	case CodeConnect, CodeTimeout:
		return ExitConnect
	default:
		return ExitInternal
	}
}

// RetriableFor 根据 ok 与 error.code 给出信封 retriable 建议值；调用方显式写入 Envelope.Retriable。
func RetriableFor(code string, ok bool) bool {
	if ok {
		return false
	}
	switch code {
	case CodeConnect, CodeTimeout:
		return true
	default:
		return false
	}
}

// Write 将 envelope 写到 w（通常 os.Stdout），末尾换行。
func Write(w io.Writer, env Envelope) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(env)
}

// WriteAndExit 写 JSON 并以对应码退出（供 main 使用）。
func WriteAndExit(env Envelope) {
	_ = Write(os.Stdout, env)
	if env.OK {
		os.Exit(ExitOK)
	}
	if env.Error != nil {
		os.Exit(ExitForCode(env.Error.Code))
	}
	os.Exit(ExitInternal)
}

// MetaOptions 描述构造信封时调用方提供的可变运行元数据（Version 由本包统一填充）。
type MetaOptions struct {
	Host      string
	Timeout   time.Duration
	Truncated bool
}

// OK 构造业务成功信封：在构造期强制锁定 OK=true、Error=nil、Retriable=false 与当前 CLI Version。
func OK(action string, opt MetaOptions, result any) Envelope {
	return Envelope{
		OK:        true,
		Action:    action,
		Retriable: RetriableFor("", true),
		Error:     nil,
		Meta:      buildMeta(opt),
		Result:    mustResult(result),
	}
}

// Fail 构造业务失败信封：在构造期强制锁定 OK=false、ErrorBody、按错误码推导的 Retriable 与当前 CLI Version。
// 若 code 为空则兜底归为 CodeInternal，避免产生缺少错误码的非法失败信封。
func Fail(action, code, msg string, opt MetaOptions, result any) Envelope {
	if code == "" {
		code = CodeInternal
	}
	return Envelope{
		OK:        false,
		Action:    action,
		Retriable: RetriableFor(code, false),
		Error:     &ErrorBody{Code: code, Message: msg},
		Meta:      buildMeta(opt),
		Result:    mustResult(result),
	}
}

func buildMeta(opt MetaOptions) Meta {
	return Meta{
		Version:   version.Version,
		Host:      hostPtr(opt.Host),
		TimeoutMs: opt.Timeout.Milliseconds(),
		Truncated: opt.Truncated,
	}
}

// hostPtr 辅助：空串表示 null host。
func hostPtr(host string) *string {
	if host == "" {
		return nil
	}
	return &host
}

// mustResult 将任意可 JSON 序列化值转为 RawMessage。
func mustResult(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}
