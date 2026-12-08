# ssh-remote

本机 AI Agent 用的 **Skill + Go 薄 CLI**：封装系统 OpenSSH，对 `~/.ssh/config`（Windows 为 `%USERPROFILE%\.ssh\config`）中的 Host 做排障与有限文件操作。支持 macOS、Linux（含 WSL）与原生 Windows；**Windows 环境下优先推荐在 WSL 中按 Linux 使用**以获得完整体验。

- **不是 MCP**（对照开源方案：[`ssh-mcp`](https://github.com/tufantunc/ssh-mcp)、[`ssh-mcp-server`](https://github.com/classfang/ssh-mcp-server)）
- 合同见 [`docs/spec/s2-cli-skill.md`](docs/spec/s2-cli-skill.md)
- 决策见 [`docs/adr/`](docs/adr/)（含 [ADR-0003](docs/adr/0003-no-session-reuse-daily-ops.md)：日常排障不做 Session）
- 连接复用说明见 [`docs/notes/connection-reuse-vs-session.md`](docs/notes/connection-reuse-vs-session.md)
- 领域词见 [`CONTEXT.md`](CONTEXT.md)

## 特性

- 复用系统 `ssh` / `scp` 与 `~/.ssh/config`（含跳板、密钥、端口）
- 同 Host 多次调用复用 **SSH 握手**（ControlMaster，仅 macOS / Linux / WSL；原生 Windows 自动关闭），不是交互 Session
- 子命令：`hosts` · `exec` · `get` · `put`
- stdout **始终为单个 JSON**，便于 Agent 解析
- CLI 层强制：命令黑名单、写路径白名单、超时与大小上限

## 平台支持与 Windows 限制

- **推荐环境**：macOS、Linux 或 **Windows WSL**（在 WSL 内按 Linux 使用，支持全部特性）。
  - 在 WSL 中复用 Windows 已有 SSH 配置时，建议将 `C:\Users\<用户名>\.ssh\` 下的 `config` 与密钥**复制到 WSL 的 `~/.ssh/`**，去除 CRLF（`sed -i 's/\r$//' ~/.ssh/config`）并设置 `chmod 700 ~/.ssh && chmod 600 ~/.ssh/config ~/.ssh/id_*`；不要直接软链接或指向 `/mnt/c/...` 下的私钥（默认 `0777` 权限会被 OpenSSH 拒绝）。
- **原生 Windows 支持状态**：核心子命令（`hosts`、`doctor`、`policy`、`exec`、`get`、`put`）、JSON 合同与安全策略均可用，但存在以下**明确不支持或受限项**：
  1. **不支持 `ControlMaster` 握手复用**：Windows 系统自带 OpenSSH（Win32-OpenSSH）不支持 Unix domain socket 连接复用，CLI 会在 Windows 上自动关闭（`doctor` 中 `mux_enabled` 恒为 `false`）。每次调用都会重新走完整 SSH 握手与跳板，高频连续调用耗时高于 Linux / macOS / WSL。
  2. **不支持整棵子进程树超时清理**：Windows 无 POSIX `Setpgid` 进程组，命令超时时仅强杀主 `ssh.exe` / `scp.exe` 进程；若配置了 `ProxyJump`，衍生的跳板子进程可能短暂残留。
  3. **不支持 Windows 作为远端目标机**：本工具仅针对远端 Linux / POSIX 主机（内部依赖远端 `$HOME`、`stat`、`mkdir -p`、POSIX 单引号等命令）。
  4. **仅保证兼容 Windows 系统自带 OpenSSH 客户端**：请确保 `PATH` 中优先命中 `C:\Windows\System32\OpenSSH`；若命中 Git Bash / MSYS2 的 `scp`，传入 `C:\...` 盘符路径可能被误判为远程主机名。
  5. **Shell 语法与伪终端差异**：PowerShell 无 `<<'EOF'`，需用 `@'...'@ | ssh-remote exec <host> --stdin`（CLI 会自动将 `\r\n` 归一化为 `\n`）；在 Git Bash（mintty）下直接裸跑 `--stdin`（不接管道/重定向）会阻塞等待输入而非立即报 usage 错误。

## 安装

**推荐：GitHub Release 预编译二进制**（不需要 Go）。在 [Releases](https://github.com/CodingOX/ssh-remote/releases) 选择已发布的 `vMAJOR.MINOR.PATCH`，下载与本机匹配的归档和同页的 `SHA256SUMS`，校验后安装：

```bash
# 以 v0.2.0、macOS Apple Silicon 为例；版本与平台必须替换为 Release 中实际存在的资产。
VERSION=v0.2.0
PLATFORM=darwin_arm64
ARCHIVE="ssh-remote_${VERSION}_${PLATFORM}.tar.gz"
curl -fLO "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/${ARCHIVE}"
curl -fLO "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/SHA256SUMS"
grep " ${ARCHIVE}$" SHA256SUMS | shasum -a 256 -c -
tar -xzf "${ARCHIVE}"
mkdir -p "${HOME}/.local/bin"
install -m 0755 "ssh-remote_${VERSION}_${PLATFORM}/ssh-remote" "${HOME}/.local/bin/ssh-remote"
"${HOME}/.local/bin/ssh-remote" version
```

> Linux 通常使用 `sha256sum -c -` 替代 `shasum -a 256 -c -`。若 `~/.local/bin` 不在 PATH，请自行加入 shell 配置后重开终端。仅下载 Release 页面实际列出的资产；不要猜测版本、平台名或校验和。

Windows PowerShell（若无需 WSL，选择 Release 中的 `windows_amd64` 或 `windows_arm64` `.zip` 归档）：

```powershell
$VERSION = "v0.2.0"
$PLATFORM = "windows_amd64"
$ARCHIVE = "ssh-remote_${VERSION}_${PLATFORM}.zip"
Invoke-WebRequest "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/${ARCHIVE}" -OutFile $ARCHIVE
Invoke-WebRequest "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/SHA256SUMS" -OutFile SHA256SUMS
(Get-FileHash $ARCHIVE -Algorithm SHA256).Hash   # 与 SHA256SUMS 中对应行核对一致
Expand-Archive $ARCHIVE -DestinationPath .
# 将解压出的 ssh-remote.exe 放入 PATH 中的目录，再运行：
ssh-remote version
```

**备选：Go 安装**（需要 Go 1.22+）：

```bash
go install github.com/CodingOX/ssh-remote/cmd/ssh-remote@latest
ssh-remote version
```

**固定源码版本构建**（需要 Go 1.22+）：

```bash
git clone https://github.com/CodingOX/ssh-remote.git
cd ssh-remote
git checkout <verified-tag-or-commit>
go build -o bin/ssh-remote ./cmd/ssh-remote
./bin/ssh-remote version
# Windows PowerShell / CMD（需带 .exe 后缀）：
# go build -o bin/ssh-remote.exe ./cmd/ssh-remote
# .\bin\ssh-remote.exe version
```

需要本机已安装 OpenSSH 客户端（`ssh`、`scp`；Windows 10/11 请在「可选功能」中启用系统自带 OpenSSH 客户端）。安装后先运行 `ssh-remote doctor <host>`：`result.ssh_binary` 与 `result.scp_binary` 都为 `true` 才满足运行前置条件。

> 📖 从零到可用的完整引导（SSH 建立、policy.toml、首次验证清单）见 [`docs/quickstart.md`](docs/quickstart.md)。
## 用法

```bash
ssh-remote hosts
ssh-remote exec <host> -- <command...>
ssh-remote exec <host> --stdin <<'EOF'
psql -c 'SELECT name FROM pg_available_extensions'
EOF
# Windows PowerShell 使用 here-string 管道传入 --stdin：
# @'
# psql -c 'SELECT name FROM pg_available_extensions'
# '@ | ssh-remote exec <host> --stdin
ssh-remote get  <host> <remote-path> [local-path]
ssh-remote put  <host> <local-path> <remote-path>
```

全局 flag：`--config`、`--policy`、`--timeout`、`--workdir`（支持放在子命令前或后；`exec` 需放在 `--` 之前）。`exec` 另支持 `--stdin` 从标准输入原样读取命令，避免本机 shell 引号转义。

策略默认：

| 项 | 默认 |
| --- | --- |
| 超时 | 60s |
| 输出上限 | stdout/stderr 各 1MiB |
| 文件上限 | 5MiB |
| put 白名单 | `/tmp/`、`~/agent-drop/` |

可选配置：`~/.config/ssh-remote/policy.toml`（Windows 为 `%USERPROFILE%\.config\ssh-remote\policy.toml`；示例见 `config/policy.example.toml`；建立与匹配规则见 [`docs/quickstart.md`](docs/quickstart.md) §3）。

## Skill

草稿：[`skill/ssh-remote/SKILL.md`](skill/ssh-remote/SKILL.md)

安装到 pi：复制到 `~/.pi/agent/skills/ssh-remote/`（或项目 skills 目录）。

## 项目结构

```text
cmd/ssh-remote/     CLI 入口与 flag 解析
internal/
  app/              hosts/exec/get/put 业务
  policy/           策略加载与强制
  runner/           调用系统 ssh/scp
  response/         JSON 信封与退出码
  sshconfig/        解析 Host 别名
  version/          版本号
config/             policy 示例
docs/               Spec 与 ADR
skill/              Agent Skill 草稿
```

## 测试

```bash
go test ./...
```

## 二期

NPM 多平台二进制包装、审计等见 Spec §11。交互 Session 不在本产品范围，见 [ADR-0003](docs/adr/0003-no-session-reuse-daily-ops.md)。

## License

MIT
