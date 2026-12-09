# ssh-remote

[![npm version](https://img.shields.io/npm/v/@codingox/ssh-remote?logo=npm&color=cb3837)](https://www.npmjs.com/package/@codingox/ssh-remote)
[![GitHub Release](https://img.shields.io/github/v/release/CodingOX/ssh-remote?logo=github)](https://github.com/CodingOX/ssh-remote/releases)
[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](https://github.com/CodingOX/ssh-remote/blob/main/LICENSE)

**简体中文** | [English](https://github.com/CodingOX/ssh-remote/blob/main/README.en.md)

面向本机 AI Agent 的 **运维 Skill + Go 薄 CLI**：封装系统原生 OpenSSH，基于你已有的 `~/.ssh/config` 安全执行远端只读排障、受限文件传输与已审脚本运行。

## 为什么选择 ssh-remote

相比让 Agent 直接拼裸 `ssh` / `scp` 命令，或常驻一个 SSH MCP Server（如 [`ssh-mcp`](https://github.com/tufantunc/ssh-mcp)、[`ssh-mcp-server`](https://github.com/classfang/ssh-mcp-server)），`ssh-remote` 采用 **Skill + 单二进制薄 CLI** 路线：

- **零重复配置**：直接复用系统 `ssh` / `scp` 与 `~/.ssh/config`（含跳板 `ProxyJump`、密钥、端口与 `Include`），不自建 SSH 协议栈，不保存任何密码或私钥。
- **不占上下文且确定性强**：不是 MCP，不注入长驻 tool schema；每次调用向 `stdout` 输出**单个 JSON 对象**并配机器可读退出码（`0`–`6`），便于 Agent 稳定解析与错误分流。
- **CLI 层强制安全护栏**：内置高危命令黑名单、只读模式、远端/本机路径隔离、输出与文件大小上限、整体超时清理——规则在二进制层强制执行，而非仅靠提示词约束。
- **轻量连接复用，非交互 Session**：在 macOS / Linux / WSL 上通过 OpenSSH `ControlMaster` 复用同一 Host 的 SSH 握手加速连续命令，不维护有状态交互 PTY / Session（详见 [ADR-0003](https://github.com/CodingOX/ssh-remote/blob/main/docs/adr/0003-no-session-reuse-daily-ops.md)）。
- **单二进制内嵌 Skill 与引导式初始化**：通过 Go `go:embed` 将与当前版本完全对齐的 Agent Skill 与 `policy.toml` 模板打进单二进制，一行 `ssh-remote init` 或 `ssh-remote install-skill` 即可完成环境检测、8 类主流 Agent 目录自动探测与按文件增量同步，告别手动拷贝与版本漂移。

## 快速开始

### 1. 安装 CLI

**推荐：通过 npm / pnpm 全局安装**（需要 Node.js 18+，无需 Go）：

```bash
npm install -g @codingox/ssh-remote
# 或使用 pnpm
pnpm add -g @codingox/ssh-remote

ssh-remote version
```

> **说明：** 主包 `@codingox/ssh-remote` 通过 `optionalDependencies` 自动拉取对应平台的预编译 Go 静态二进制（macOS / Linux / Windows × amd64 / arm64），**不含 `postinstall` 脚本**、不设 `libc` 限制，兼容国内镜像、`pnpm` 严格模式及 glibc / musl 发行版，并附带 npm provenance 构建溯源认证。

<details>
<summary>其他安装方式：GitHub Release 预编译归档 / Go 安装 / 源码构建</summary>

#### GitHub Release 预编译二进制（无需 Go 与 Node.js）

在 [Releases](https://github.com/CodingOX/ssh-remote/releases) 选择已发布的 `vMAJOR.MINOR.PATCH`，下载对应平台的归档与同页 `SHA256SUMS` 并校验：

```bash
# macOS / Linux / WSL 示例（以 v0.3.0、macOS Apple Silicon 为例；按实际版本与平台替换）
VERSION=v0.3.0
PLATFORM=darwin_arm64
ARCHIVE="ssh-remote_${VERSION}_${PLATFORM}.tar.gz"
curl -fLO "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/${ARCHIVE}"
curl -fLO "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/SHA256SUMS"
grep " ${ARCHIVE}$" SHA256SUMS | shasum -a 256 -c -    # Linux 使用 sha256sum -c -
tar -xzf "${ARCHIVE}"
mkdir -p "${HOME}/.local/bin"
install -m 0755 "ssh-remote_${VERSION}_${PLATFORM}/ssh-remote" "${HOME}/.local/bin/ssh-remote"
"${HOME}/.local/bin/ssh-remote" version
```

```powershell
# 原生 Windows PowerShell（选择 windows_amd64 或 windows_arm64 的 .zip 归档）
$VERSION = "v0.3.0"
$PLATFORM = "windows_amd64"
$ARCHIVE = "ssh-remote_${VERSION}_${PLATFORM}.zip"
Invoke-WebRequest "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/${ARCHIVE}" -OutFile $ARCHIVE
Invoke-WebRequest "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/SHA256SUMS" -OutFile SHA256SUMS
(Get-FileHash $ARCHIVE -Algorithm SHA256).Hash   # 与 SHA256SUMS 对应条目核对一致
Expand-Archive $ARCHIVE -DestinationPath .
# 将解压出的 ssh-remote.exe 放入 PATH 中的目录，再运行：
ssh-remote version
```

#### Go 安装（需要 Go 1.22+）

```bash
go install github.com/CodingOX/ssh-remote/cmd/ssh-remote@latest
ssh-remote version
```

#### 固定版本源码构建（需要 Go 1.22+）

```bash
git clone https://github.com/CodingOX/ssh-remote.git
cd ssh-remote
git checkout v0.3.0
go build -o bin/ssh-remote ./cmd/ssh-remote
./bin/ssh-remote version
# Windows PowerShell / CMD（需带 .exe 后缀）：
# go build -o bin/ssh-remote.exe ./cmd/ssh-remote
# .\bin\ssh-remote.exe version
```

</details>

> **前置条件：** 本机需已安装 OpenSSH 客户端（`ssh`、`scp`；Windows 10/11 请在「可选功能」中启用系统自带 OpenSSH 客户端）。

### 2. 引导式初始化与安装 Agent Skill（推荐）

CLI 二进制已通过 `go:embed` 内嵌与当前版本严格对齐的 [`skill/ssh-remote/`](https://github.com/CodingOX/ssh-remote/tree/main/skill/ssh-remote)（含 `SKILL.md` 与 `references/` 下 4 篇参考手册）以及 `policy.toml` 模板，**无需手动克隆或复制目录**，按文件增量同步且绝不删除目录内用户自定义文件。

**方式 A：运行完整四步引导向导（新上手推荐）**

`ssh-remote init` 会依次引导完成：**① 本机 OpenSSH（`ssh`/`scp`/`ControlMaster`）检查 → ② 自动探测并增量安装 Agent Skill → ③ 检查或生成 `policy.toml`（保持默认 / 标准模板 / 严格只读模板） → ④ 扫描 `~/.ssh/config` Host 并可选执行 `doctor` 连通性验证**：

```bash
# 终端交互式四步向导（提示走 stderr，最终摘要单 JSON 走 stdout）
ssh-remote init

# 预览初始化计划，不落盘、不发远端探测
ssh-remote init --dry-run

# 非交互一键初始化（如安装到 Claude + Codex、启用只读策略并探测指定 Host）
ssh-remote init --target claude,codex --policy-mode readonly --doctor prod-api --yes
```

`init` 常用旗标：`--target <ids>`、`--dir <path>`、`--policy-mode <keep|default|readonly>`、`--doctor <host>`、`--skip-skill`、`--skip-policy`、`--skip-doctor`、`--force`（允许非交互覆盖已有 `policy.toml`）、`--dry-run`、`--yes` / `-y`。

**方式 B：仅安装或升级内嵌 Agent Skill**

```bash
ssh-remote install-skill                              # 终端交互选择目标并预览文件差异
ssh-remote install-skill --list                       # 查看所有内置支持目标及本机探测状态
ssh-remote install-skill --target claude,codex --dry-run
ssh-remote install-skill --target antigravity,cursor --yes
ssh-remote install-skill --dir /path/to/skills --yes  # 自定义目录（自动补全 ssh-remote 子目录）
```

内置探测与支持的 Agent 目录：

| 目标 ID | 工具 | 默认安装路径 |
| :--- | :--- | :--- |
| `agents` | 通用项目级 | `<cwd>/.agents/skills/ssh-remote` |
| `claude` | Claude Code | `~/.claude/skills/ssh-remote` |
| `pi` | pi | `~/.pi/agent/skills/ssh-remote` |
| `codex` | Codex | `~/.codex/skills/ssh-remote`（优先尊重 `$CODEX_HOME`） |
| `gemini` | Gemini CLI | `~/.gemini/skills/ssh-remote` |
| `antigravity` | Antigravity | `~/.gemini/config/skills/ssh-remote` |
| `cursor` | Cursor | `~/.cursor/skills/ssh-remote` |
| `opencode` | OpenCode | `~/.config/opencode/skills/ssh-remote`（优先尊重 `$XDG_CONFIG_HOME`） |

> **说明：** `init` 与 `install-skill` 均不因缺失或损坏的 `policy.toml` 阻断运行；交互式提示仅输出到 `stderr`，`stdout` 仍严格输出单个 JSON 对象；在非 TTY（如被 Agent 或脚本调用）下请传 `--list`、`--dry-run` 或 `--yes`，不会阻塞挂起。

### 3. 首次验证

确认 `~/.ssh/config`（Windows 为 `%USERPROFILE%\.ssh\config`）已配置目标 Host 后，运行：

```bash
ssh-remote hosts                   # 列出已解析的非通配 Host 别名
ssh-remote doctor prod-api         # 检查本机 ssh/scp、Host 配置、策略与连通探测
ssh-remote exec prod-api -- uptime # 执行一条只读命令，确认返回 ok: true
```

`doctor` 结果中 `result.ssh_binary` 与 `result.scp_binary` 均为 `true` 即满足运行前置条件。从零建密与配置 `policy.toml` 的完整步骤见 [快速上手指南](https://github.com/CodingOX/ssh-remote/blob/main/docs/quickstart.md)。

## 用法与 JSON 合同

### 子命令速查

| 子命令 | 说明 |
| :--- | :--- |
| `ssh-remote init` | 四步引导式初始化：OpenSSH 检查、安装 Skill、生成 `policy.toml` 与 `doctor` 验证（不因坏配置阻断） |
| `ssh-remote install-skill` | 安装或增量更新 CLI 内嵌的 Agent Skill（支持 `--list`、`--target`、`--dir`、`--dry-run`、`--yes`） |
| `ssh-remote version` | 输出版本 JSON（不加载 `policy.toml`） |
| `ssh-remote hosts` | 列出 `~/.ssh/config` 中非通配 Host 别名与寻址字段 |
| `ssh-remote doctor <host>` | 检查本机 `ssh` / `scp`、Host 解析、策略与可选连通探测 |
| `ssh-remote policy` | 输出当前生效策略快照 |
| `ssh-remote exec <host> -- <command...>` | 远端执行简单命令（`--` 后参数以空格拼接） |
| `ssh-remote exec <host> --stdin` | 从标准输入原样读取命令，彻底规避本机 shell 引号转义 |
| `ssh-remote get <host> <remote-path> [local-path]` | 下载远端小文件到本地 |
| `ssh-remote put <host> <local-path> <remote-path>` | 上传本地小文件到远端写白名单路径内 |

全局 flag：`--config`、`--policy`、`--timeout`、`--workdir`（支持放在子命令前或后；`exec` 需放在 `--` 之前）。

```bash
# 含引号、SQL、管道或远端变量时，推荐用 --stdin 搭配单引号 heredoc
ssh-remote exec prod-api --stdin <<'EOF'
psql -c 'SELECT name FROM pg_available_extensions'
EOF

# Windows PowerShell 对应写法（CLI 自动将 \r\n 归一化为 \n）：
# @'
# psql -c 'SELECT name FROM pg_available_extensions'
# '@ | ssh-remote exec prod-api --stdin

ssh-remote get prod-api /etc/nginx/nginx.conf /tmp/nginx.conf
ssh-remote put prod-api ./fix.sh /tmp/fix.sh
```

### JSON 响应与退出码

除 `help` / `-h` / `--help` 写 `stderr` 外，所有调用的 `stdout` 均只输出单个 JSON 对象（`stderr` 仅供人类调试，不作为契约）：

```json
{
  "ok": true,
  "action": "exec",
  "retriable": false,
  "error": null,
  "meta": { "version": "v0.3.0", "host": "prod-api", "timeout_ms": 60000 },
  "result": { "command": "uptime", "exit_code": 0, "stdout": "...", "stderr": "", "workdir": null }
}
```

| 退出码 | `error.code` | 含义 | `retriable` |
| :---: | :--- | :--- | :---: |
| `0` | `null` | 执行成功 | `false` |
| `1` | `usage` / `local_fs` | 参数用法错误或本地文件异常 | `false` |
| `2` | `policy_denied` | 被安全策略拦截 | `false` |
| `3` | `remote_exit` | 远端命令返回非零退出码 | `false` |
| `4` | `connect` / `timeout` | SSH 连接失败或命令/传输超时 | `true` |
| `5` | `internal` | CLI 或包装层内部错误 | `false` |
| `6` | `remote_fs` | 已连通但远端路径、权限或文件类型异常 | `false` |

完整字段定义见 [JSON 合同参考](https://github.com/CodingOX/ssh-remote/blob/main/skill/ssh-remote/references/json-contract.md)。

## 安全策略默认

无配置文件时内置安全默认即生效，可选配置位于 `~/.config/ssh-remote/policy.toml`（优先读取 `$XDG_CONFIG_HOME/ssh-remote/policy.toml`；Windows 为 `%USERPROFILE%\.config\ssh-remote\policy.toml`），示例见 [`config/policy.example.toml`](https://github.com/CodingOX/ssh-remote/blob/main/config/policy.example.toml)。

| 策略项 | 配置键 | 默认值 / 行为 |
| :--- | :--- | :--- |
| 超时 | `command_timeout_ms` | `60s`（可被 `--timeout` 覆盖） |
| 输出上限 | `max_output_bytes` | `stdout` / `stderr` 各 `1 MiB`（超限置 `meta.truncated = true`） |
| 文件上限 | `max_file_bytes` | `get` / `put` 单文件 `5 MiB` |
| 命令长度上限 | `max_command_chars` | 单条命令 `5000` 字符 |
| 只读模式 | `read_only` | `false`；设为 `true` 时拒绝 `put`，`exec` 仅放行冻结只读集合且禁 shell 控制符 |
| 命令拦截 | `command_denylist` / `command_allowlist` | 内置高危命令黑名单 + 命令位硬拦截（`reboot` / `shutdown` / `halt` / `poweroff` / `eval`） |
| `put` 远端白名单 | `write_allowlist` | `/tmp/`、`~/agent-drop/` |
| `get` 远端黑名单 | `read_denylist` | `~/.ssh/`、`/etc/shadow`、`authorized_keys`（另硬编码拒读任意 `/.ssh/`） |
| 本机路径黑名单 | `local_denylist` | `~/.ssh/`（`get` 本机目标另硬编码禁写 `.git/`） |
| 审计日志（可选） | `audit_log` | `""`（关闭）；设为本机路径（支持 `~/`）后追加脱敏 JSONL，10 MiB × 5 份轮转 |

> **重要：** `policy.toml` 采用**严格校验**（未知键直接报错，防拼写静默失效）；所有列表键（`write_allowlist`、`command_denylist`、`command_allowlist`、`read_denylist`、`local_denylist`）均为**覆盖式替换**，自定义时须保留所需默认条目，改完后可用 `ssh-remote policy` 核对当前生效快照。

## 平台支持与 Windows 限制

Windows 环境下**优先推荐在 WSL 中按 Linux 使用**以获得完整体验。

| 环境 | 核心命令与安全策略 | `ControlMaster` 握手复用 | 进程组整树超时清理 |
| :--- | :---: | :---: | :---: |
| macOS（arm64 / amd64） | 支持 | 支持 | 支持 |
| Linux / Windows WSL（arm64 / amd64） | 支持 | 支持 | 支持 |
| 原生 Windows（amd64 / arm64） | 支持 | 不支持（自动关闭） | 仅强杀主进程 |

<details>
<summary>查看 WSL SSH 配置迁移建议与原生 Windows 详细限制</summary>

- **在 WSL 中复用 Windows 已有 SSH 配置**：建议将 `C:\Users\<用户名>\.ssh\` 下的 `config` 与密钥**复制到 WSL 的 `~/.ssh/`**，去除 CRLF（`sed -i 's/\r$//' ~/.ssh/config`）并设置 `chmod 700 ~/.ssh && chmod 600 ~/.ssh/config ~/.ssh/id_*`；不要直接软链接或指向 `/mnt/c/...` 下的私钥（默认 `0777` 权限会被 OpenSSH 拒绝）。
- **原生 Windows 明确不支持或受限项**：
  1. **不支持 `ControlMaster` 握手复用**：Win32-OpenSSH 不支持 Unix domain socket 连接复用，CLI 在 Windows 上自动关闭（`doctor` 中 `mux_enabled` 恒为 `false`），每次调用会重新走完整握手与跳板。
  2. **不支持整棵子进程树超时清理**：Windows 无 POSIX `Setpgid` 进程组，命令超时时仅强杀主 `ssh.exe` / `scp.exe` 进程；配置了 `ProxyJump` 时衍生的跳板子进程可能短暂残留。
  3. **不支持 Windows 作为远端目标机**：本工具仅面向远端 Linux / POSIX 主机（内部依赖远端 `$HOME`、`stat`、`mkdir -p` 与 POSIX 单引号等）。
  4. **仅保证兼容 Windows 系统自带 OpenSSH 客户端**：请确保 `PATH` 优先命中 `C:\Windows\System32\OpenSSH`；若命中 Git Bash / MSYS2 的 `scp`，传入 `C:\...` 盘符路径可能被误判为远程主机名。
  5. **Shell 语法与伪终端差异**：PowerShell 无 `<<'EOF'`，请改用 `@'...'@ | ssh-remote exec <host> --stdin`（CLI 会自动将 `\r\n` 归一化为 `\n`）；在 Git Bash（mintty）下裸跑 `--stdin`（不接管道/重定向）会阻塞等待输入而非立即报 `usage` 错误。

</details>

## 开发与文档导航

| 文档 | 内容 |
| :--- | :--- |
| [快速上手](https://github.com/CodingOX/ssh-remote/blob/main/docs/quickstart.md) | SSH 建密、`policy.toml` 配置、路径匹配规则与首次验证清单 |
| [Spec 合同](https://github.com/CodingOX/ssh-remote/blob/main/docs/spec/s2-cli-skill.md) | S2 可验收契约基线与二期规划（目录递归传输、per-host 策略等） |
| [ADR 架构决策](https://github.com/CodingOX/ssh-remote/tree/main/docs/adr) | 为什么用薄 CLI 封装系统 OpenSSH、JSON 合同与不做交互 Session |
| [连接复用说明](https://github.com/CodingOX/ssh-remote/blob/main/docs/notes/connection-reuse-vs-session.md) | OpenSSH `ControlMaster` 握手复用 vs 交互 Session 辨析 |
| [领域术语](https://github.com/CodingOX/ssh-remote/blob/main/CONTEXT.md) | 项目统一领域词表 |

<details>
<summary>项目目录结构与本地测试命令</summary>

```text
cmd/ssh-remote/     CLI 入口与 flag 解析
internal/
  app/              hosts / doctor / policy / exec / get / put 业务
  setup/            引导式 init 四步向导与多 Agent Skill 增量同步引擎
  policy/           策略加载、只读/命令/路径校验与限额强制
  runner/           调用系统 ssh / scp 与跨平台进程超时清理
  response/         统一 JSON 信封与退出码映射
  sshconfig/        解析 OpenSSH Host 别名与 Include
  audit/            JSONL 脱敏审计日志与轮转模块（通过 policy.toml 的 audit_log 可选开启）
  version/          语义版本号注入点
config/             policy.toml 示例配置与 go:embed 模板入口
docs/               快速上手、Spec、ADR 与设计说明
npm/                @codingox/ssh-remote 多平台 npm 包装壳、组装/发布脚本与 Node 单测
skill/              可安装的 Agent Skill（SKILL.md + references/ + go:embed 打包入口）
```

```bash
# 运行 Go 与 Node 全量单测
go test ./...
node --test npm/test/*.test.js

# 在 macOS / Linux 上校验 Windows 交叉编译测试
GOOS=windows GOARCH=amd64 go test -exec=true ./...
```

</details>

## License

[MIT](https://github.com/CodingOX/ssh-remote/blob/main/LICENSE)
