# ssh-remote

本机 AI Agent 用的 **Skill + Go 薄 CLI**：封装系统 OpenSSH，对 `~/.ssh/config`（Windows 为 `%USERPROFILE%\.ssh\config`）中的 Host 做排障与有限文件操作。支持 macOS、Linux（含 WSL）与原生 Windows；**Windows 环境下优先推荐在 WSL 中按 Linux 使用**以获得完整体验（原生限制见[平台支持与 Windows 限制](#平台支持与-windows-限制)）。

- **不是 MCP**（对照开源方案：[`ssh-mcp`](https://github.com/tufantunc/ssh-mcp)、[`ssh-mcp-server`](https://github.com/classfang/ssh-mcp-server)）
- **文档导航**：[快速上手](docs/quickstart.md) · [Spec 合同](docs/spec/s2-cli-skill.md) · [ADR 决策](docs/adr/)（含 [ADR-0003](docs/adr/0003-no-session-reuse-daily-ops.md)：日常排障不做 Session） · [连接复用说明](docs/notes/connection-reuse-vs-session.md) · [领域词](CONTEXT.md)

## 特性

- 复用系统 `ssh` / `scp` 与 `~/.ssh/config`（含跳板、密钥、端口与 `Include`）
- 同 Host 多次调用复用 **SSH 握手**（`ControlMaster`，仅 macOS / Linux / WSL；原生 Windows 自动关闭），不是交互 Session
- 7 个子命令：`hosts` · `doctor` · `policy` · `exec`（含 `--stdin`） · `get` · `put` · `version`
- `stdout` **始终为单个 JSON 对象**并配机器可读退出码，便于 Agent 解析
- CLI 层强制安全策略：命令黑名单/白名单、只读模式、远端与本机路径保护、超时与大小上限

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

> [!NOTE]
> Linux 通常使用 `sha256sum -c -` 替代 `shasum -a 256 -c -`。若 `~/.local/bin` 不在 PATH，请自行加入 shell 配置后重开终端。仅下载 Release 页面实际列出的资产，不要猜测版本、平台名或校验和。

Windows PowerShell（若不使用 WSL，选择 Release 中的 `windows_amd64` 或 `windows_arm64` `.zip` 归档）：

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

**备选：npm / pnpm 全局安装**（不需要 Go，需要 Node.js 18+）：

```bash
# 需在首个包含 npm 产物的正式版本（如 v0.3.0+）实际发布至 npm 后使用
npm install -g @codingox/ssh-remote
# 或 pnpm（无 postinstall 脚本，自动通过 optionalDependencies 拉取本机平台静态二进制）
pnpm add -g @codingox/ssh-remote
ssh-remote version
```

> [!NOTE]
> 主包 `@codingox/ssh-remote` 通过 `optionalDependencies` 按本机平台安装 6 平台预编译 Go 静态二进制子包（macOS / Linux / Windows × amd64 / arm64，不限制 glibc/musl，兼容国内镜像）；不含 `postinstall` 脚本。若目标版本尚未发布至 npm，请使用 GitHub Release 预编译二进制或 Go 安装。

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

> [!TIP]
> 从零到可用的完整引导（SSH 建密、`policy.toml`、首次验证清单）见 [`docs/quickstart.md`](docs/quickstart.md)。

## 用法

| 子命令 | 说明 |
| :--- | :--- |
| `ssh-remote version` | 输出版本 JSON（不加载 `policy.toml`） |
| `ssh-remote hosts` | 列出 `~/.ssh/config` 中非通配 Host 别名与寻址字段 |
| `ssh-remote doctor <host>` | 检查本机 `ssh`/`scp`、Host 解析、策略与可选连通探测 |
| `ssh-remote policy` | 输出当前生效策略快照 |
| `ssh-remote exec <host> -- <command...>` | 远端执行简单命令（`--` 后参数以空格拼接） |
| `ssh-remote exec <host> --stdin` | 从标准输入原样读取命令，规避本机 shell 引号转义 |
| `ssh-remote get <host> <remote-path> [local-path]` | 下载远端小文件到本地 |
| `ssh-remote put <host> <local-path> <remote-path>` | 上传本地小文件到写路径白名单内 |

常用示例：

```bash
ssh-remote version
ssh-remote hosts
ssh-remote doctor prod-api
ssh-remote policy
ssh-remote exec prod-api -- uptime
ssh-remote exec prod-api --stdin <<'EOF'
psql -c 'SELECT name FROM pg_available_extensions'
EOF
# Windows PowerShell 使用 here-string 管道传入 --stdin：
# @'
# psql -c 'SELECT name FROM pg_available_extensions'
# '@ | ssh-remote exec prod-api --stdin
ssh-remote get prod-api /etc/nginx/nginx.conf /tmp/nginx.conf
ssh-remote put prod-api ./fix.sh /tmp/fix.sh
```

全局 flag：`--config`、`--policy`、`--timeout`、`--workdir`（支持放在子命令前或后；`exec` 需放在 `--` 之前）。`exec` 另支持 `--stdin` 从标准输入原样读取命令。

### JSON 响应与退出码

每次调用向 `stdout` 输出单个 JSON 对象（`stderr` 仅供人类调试，不作为契约）：

```json
{
  "ok": true,
  "action": "exec",
  "retriable": false,
  "error": null,
  "meta": { "version": "v0.2.0", "host": "prod-api", "timeout_ms": 60000 },
  "result": { "command": "uptime", "exit_code": 0, "stdout": "...", "stderr": "", "workdir": null }
}
```

退出码：`0` 成功 · `1` 参数或本地文件错误（`usage` / `local_fs`） · `2` 策略拒绝（`policy_denied`） · `3` 远端非零退出（`remote_exit`） · `4` 连接失败或超时（`connect` / `timeout`） · `5` 内部错误（`internal`） · `6` 远端文件系统错误（`remote_fs`）。完整字段定义见 [`skill/ssh-remote/references/json-contract.md`](skill/ssh-remote/references/json-contract.md)。

## 安全策略默认

无配置文件时内置默认即生效：

| 策略项 | 对应键 | 默认值 / 行为 |
| :--- | :--- | :--- |
| 超时 | `command_timeout_ms` | `60s`（可被 `--timeout` 覆盖） |
| 输出上限 | `max_output_bytes` | `stdout` / `stderr` 各 `1 MiB`（超限置 `meta.truncated = true`） |
| 文件上限 | `max_file_bytes` | `get` / `put` 单文件 `5 MiB` |
| 命令长度上限 | `max_command_chars` | 单条命令 `5000` 字符 |
| 只读模式 | `read_only` | `false`；设为 `true` 时拒绝 `put`，`exec` 仅放行冻结只读命令集且禁 shell 控制符 |
| 命令拦截 | `command_denylist` / `command_allowlist` | 内置高危命令黑名单 + 命令位拦截（`reboot`/`shutdown`/`halt`/`poweroff`/`eval`） |
| `put` 远端白名单 | `write_allowlist` | `/tmp/`、`~/agent-drop/` |
| `get` 远端黑名单 | `read_denylist` | `~/.ssh/`、`/etc/shadow`、`authorized_keys`（另硬编码拒读任意 `/.ssh/`） |
| 本机路径黑名单 | `local_denylist` | `~/.ssh/`（`get` 本机目标另硬编码禁写 `.git/`） |

可选配置文件：`~/.config/ssh-remote/policy.toml`（优先读取 `$XDG_CONFIG_HOME/ssh-remote/policy.toml`；Windows 为 `%USERPROFILE%\.config\ssh-remote\policy.toml`），完整示例见 [`config/policy.example.toml`](config/policy.example.toml)，路径匹配规则见 [`docs/quickstart.md`](docs/quickstart.md) §3。

> [!IMPORTANT]
> `policy.toml` 采用严格校验（**未知键直接报错**以防拼写静默失效）；所有列表键（`write_allowlist`、`command_denylist`、`command_allowlist`、`read_denylist`、`local_denylist`）均为**覆盖式替换**，自定义时须保留所需默认条目，修改前后可用 `ssh-remote policy` 核对当前生效快照。

## 平台支持与 Windows 限制

- **推荐环境**：macOS、Linux 或 **Windows WSL**（在 WSL 内按 Linux 使用，支持全部特性）。
  - 在 WSL 中复用 Windows 已有 SSH 配置时，建议将 `C:\Users\<用户名>\.ssh\` 下的 `config` 与密钥**复制到 WSL 的 `~/.ssh/`**，去除 CRLF（`sed -i 's/\r$//' ~/.ssh/config`）并设置 `chmod 700 ~/.ssh && chmod 600 ~/.ssh/config ~/.ssh/id_*`；不要直接软链接或指向 `/mnt/c/...` 下的私钥（默认 `0777` 权限会被 OpenSSH 拒绝）。
- **原生 Windows 支持状态**：核心子命令（`hosts`、`doctor`、`policy`、`exec`、`get`、`put`、`version`）、JSON 合同与安全策略均可用，但存在以下**明确不支持或受限项**：
  1. **不支持 `ControlMaster` 握手复用**：Windows 系统自带 OpenSSH（Win32-OpenSSH）不支持 Unix domain socket 连接复用，CLI 会在 Windows 上自动关闭（`doctor` 中 `mux_enabled` 恒为 `false`）。每次调用都会重新走完整 SSH 握手与跳板，高频连续调用耗时高于 Linux / macOS / WSL。
  2. **不支持整棵子进程树超时清理**：Windows 无 POSIX `Setpgid` 进程组，命令超时时仅强杀主 `ssh.exe` / `scp.exe` 进程；若配置了 `ProxyJump`，衍生的跳板子进程可能短暂残留。
  3. **不支持 Windows 作为远端目标机**：本工具仅针对远端 Linux / POSIX 主机（内部依赖远端 `$HOME`、`stat`、`mkdir -p`、POSIX 单引号等命令）。
  4. **仅保证兼容 Windows 系统自带 OpenSSH 客户端**：请确保 `PATH` 中优先命中 `C:\Windows\System32\OpenSSH`；若命中 Git Bash / MSYS2 的 `scp`，传入 `C:\...` 盘符路径可能被误判为远程主机名。
  5. **Shell 语法与伪终端差异**：PowerShell 无 `<<'EOF'`，需用 `@'...'@ | ssh-remote exec <host> --stdin`（CLI 会自动将 `\r\n` 归一化为 `\n`）；在 Git Bash（mintty）下直接裸跑 `--stdin`（不接管道/重定向）会阻塞等待输入而非立即报 usage 错误。

## Skill

入口：[`skill/ssh-remote/SKILL.md`](skill/ssh-remote/SKILL.md)（配套 `references/` 下的安装、配置、JSON 合同与安全传输 4 篇参考手册）。

安装方式：将**整个 `skill/ssh-remote/` 目录**（含 `references/`）复制到所用 Agent 的 skills 目录（例如 pi 为 `~/.pi/agent/skills/ssh-remote/`，或放入对应项目的 skills 目录）。

## 项目结构

```text
cmd/ssh-remote/     CLI 入口与 flag 解析
internal/
  app/              hosts / doctor / policy / exec / get / put 业务
  policy/           策略加载、只读/命令/路径校验与限额强制
  runner/           调用系统 ssh / scp 与跨平台进程超时清理
  response/         统一 JSON 信封与退出码映射
  sshconfig/        解析 OpenSSH Host 别名与 Include
  audit/            JSONL 脱敏审计日志与轮转模块（尚未接入 CLI 主流程）
  version/          语义版本号注入点
config/             policy.toml 示例配置
docs/               快速上手、Spec、ADR 与设计说明
npm/                @codingox/ssh-remote 多平台 npm 包装壳、组装/发布脚本与 Node 单测
skill/              可安装的 Agent Skill（SKILL.md + references/）
```

## 测试

```bash
go test ./...
node --test npm/test/*.test.js
```

## 二期

`internal/audit/` 接入 CLI 主流程、目录递归传输等见 [Spec §11](docs/spec/s2-cli-skill.md)。交互 Session 不在本产品范围，见 [ADR-0003](docs/adr/0003-no-session-reuse-daily-ops.md)。

## License

[MIT](LICENSE)
