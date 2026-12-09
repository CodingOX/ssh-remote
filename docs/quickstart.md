# 快速上手（Quickstart）

从零到能用的完整引导：**安装 CLI → 检查本机 OpenSSH → 建立 SSH → 建立 policy.toml → 首次验证**。支持 macOS、Linux（含 WSL）与原生 Windows；**Windows 环境下优先推荐在 WSL 中按 Linux 使用**（原生 Windows 限制见 [`README.md`](../README.md#平台支持与-windows-限制)）。
Skill 的前置条件都在这里落地。

## 1. 安装 CLI

**方式 A：npm / pnpm 全局安装（推荐）**（不需要 Go，需要 Node.js 18+）

```bash
npm install -g @codingox/ssh-remote
# 或：pnpm add -g @codingox/ssh-remote
ssh-remote version
```

通过 `optionalDependencies` 按本机平台拉取 6 平台预编译 Go 静态二进制（`v0.3.0+` 已正式发布至 npm 并带 provenance 溯源签名），无 `postinstall` 脚本，兼容国内镜像与 glibc/musl。

**方式 B：GitHub Release 预编译二进制**（不需要 Go 与 Node.js）

在 [Releases](https://github.com/CodingOX/ssh-remote/releases) 选择实际已发布的 `vMAJOR.MINOR.PATCH`，下载匹配平台的归档与 `SHA256SUMS`；校验通过后将归档中的 `ssh-remote`（Windows 为 `ssh-remote.exe`）放入 PATH。资产名为 `ssh-remote_<version>_<darwin|linux>_<amd64|arm64>.tar.gz` 或 `ssh-remote_<version>_windows_<amd64|arm64>.zip`。macOS 使用 `shasum -a 256 -c -`，Linux 使用 `sha256sum -c -`，Windows PowerShell 使用 `Get-FileHash -Algorithm SHA256` 校验。不得猜测版本、资产名或校验和。

**方式 C：Go 安装**（需要 Go 1.22+）

```bash
go install github.com/CodingOX/ssh-remote/cmd/ssh-remote@latest
ssh-remote version
```

**方式 D：固定源码版本构建**（需要 Go 1.22+）

```bash
git clone https://github.com/CodingOX/ssh-remote.git
cd ssh-remote
git checkout <verified-tag-or-commit>
go build -o bin/ssh-remote ./cmd/ssh-remote
./bin/ssh-remote version
# Windows 需带 .exe 后缀：go build -o bin/ssh-remote.exe ./cmd/ssh-remote
```

前置：本机已装 OpenSSH 客户端（`ssh`、`scp`；Windows 10/11 请启用系统自带 OpenSSH 客户端）。安装完 CLI 后，推荐直接运行引导式初始化向导，一次性完成环境检查、Agent Skill 增量安装（支持 `.agents`、Claude Code、pi、Codex、Gemini CLI、Antigravity、Cursor、OpenCode 及自定义目录）、`policy.toml` 模板初始化与 `doctor` 连通性验证：

```bash
ssh-remote init                    # 终端交互式四步引导
ssh-remote install-skill --list    # 仅查看支持的 Agent 目录与本机探测状态
```

如需手动分步配置或排查，可继续按下方步骤操作。只有 `doctor` 返回的 `result.ssh_binary` 和 `result.scp_binary` 都为 `true` 时，才能执行远程操作。tag `vMAJOR.MINOR.PATCH` 会触发 GitHub Release 与 npm（`@codingox/ssh-remote` 6+1 包）自动构建发布。

## 2. 建立 SSH（一次性）

CLI 不自建连接，完全复用系统 OpenSSH 与 `~/.ssh/config`。

### 2.1 生成密钥（若还没有）

```bash
ssh-keygen -t ed25519 -C "your-name@machine"
# 一路回车即可，默认生成 ~/.ssh/id_ed25519(.pub)
```

### 2.2 把公钥放上目标机

```bash
ssh-copy-id user@目标机地址
# 或手动把本机 ~/.ssh/id_ed25519.pub 内容追加到目标机 ~/.ssh/authorized_keys
```

### 2.3 写 ~/.ssh/config

给目标机起一个 Host 别名（CLI 只认这个别名）：

```text
Host prod-api
    HostName 1.2.3.4
    User ubuntu
    IdentityFile ~/.ssh/id_ed25519
    # 需要跳板机时取消注释：
    # ProxyJump bastion
```

- 认证、端口、跳板全部交给系统 ssh，CLI 不存任何密码/密钥
- 多个目标机就写多个 `Host` 块

### 2.4 验证 SSH

```bash
ssh-remote hosts                       # 应能看到 prod-api（result.hosts 为对象数组）
ssh-remote doctor prod-api             # 非破坏性诊断：config 解析 + 可选 probe
ssh-remote exec prod-api -- uptime     # 应返回 ok:true
```

`hosts` 成功时 `result.hosts[]` 每条含 `name` / `hostname` / `user` / `port` / `proxy_jump`（空字段保留键、值为 `""`）。

## 3. 建立 policy.toml（可选，默认已安全）

CLI 内置安全默认（超时 60s、put 白名单 `/tmp/` 与 `~/agent-drop/` 等），
**没有 policy 文件也能用**。只有需要放宽/收紧时才建立：

### 3.1 复制示例

```bash
cp config/policy.example.toml ~/.config/ssh-remote/policy.toml
# 或尊重 XDG：$XDG_CONFIG_HOME/ssh-remote/policy.toml
# Windows 默认路径：%USERPROFILE%\.config\ssh-remote\policy.toml
```

### 3.2 按需修改

合法键共 11 个（完整列表与注释见 `config/policy.example.toml`）：

| 键 | 说明 |
| :--- | :--- |
| `command_timeout_ms` | 整体超时（毫秒） |
| `max_output_bytes` | exec stdout/stderr 各自上限 |
| `max_file_bytes` | get/put 单文件上限 |
| `max_command_chars` | exec 命令串最大长度 |
| `read_only` | 只读模式（拒 put；exec 限冻结只读集合） |
| `command_allowlist` | 命令白名单正则（覆盖式） |
| `command_denylist` | 命令黑名单正则（覆盖式） |
| `write_allowlist` | put 远端路径白名单（覆盖式） |
| `read_denylist` | get 远端敏感路径黑名单（覆盖式） |
| `local_denylist` | put 源 / get 目标本机路径黑名单（覆盖式） |
| `audit_log` | 可选 JSONL 脱敏审计日志文件路径（空串关闭；支持 `~/`，10 MiB × 5 份轮转） |

没写的键保留内置默认；**写错键名会直接报错**（防拼写静默失效）。

> ⚠️ **覆盖式语义（最重要）**：`write_allowlist`、`command_denylist`、`read_denylist`、
> `local_denylist`、`command_allowlist` 一旦在文件里出现，就**整表替换**内置默认。
> 要放宽白名单，必须把默认条目一起带上：

```toml
write_allowlist = [
  "/tmp/",            # 内置默认，保留
  "~/agent-drop/",    # 内置默认，保留
  "/opt/",            # 自定义追加
  "~/ssh-remote/",    # 自定义追加
]
```

### 3.3 白名单匹配规则

| 写法 | 含义 |
| :--- | :--- |
| `/opt/` | 以 `/` 结尾 = **目录前缀**，`/opt/` 下任意路径都放行 |
| `/etc/hosts` | 不以 `/` 结尾 = **精确文件路径** |
| `~/ssh-remote/` | `~/` 按远端 `$HOME` 展开后再匹配 |
| 相对路径、含 `..` | 一律拒绝 |

### 3.4 验证

```bash
ssh-remote hosts                                # 文件解析失败会立刻报错
ssh-remote put prod-api ./fix.sh /opt/fix.sh    # 白名单内 → 成功
ssh-remote put prod-api ./x.sh /etc/x.sh        # 白名单外 → policy_denied（exit 2）
```

## 4. 首次验证清单

按顺序跑一遍，全部通过即就绪：

| # | 命令 | 预期 |
| :--- | :--- | :--- |
| 1 | `ssh-remote hosts` | 列出你的 Host 别名，`ok:true` |
| 2 | `ssh-remote exec prod-api -- uptime` | `ok:true`，result 带 stdout |
| 3 | `ssh-remote put prod-api ./test.sh /tmp/test.sh` | `ok:true` |
| 4 | `ssh-remote put prod-api ./test.sh /etc/test.sh` | `ok:false`，`policy_denied`，exit 2 |
| 5 | `ssh-remote exec prod-api -- 'rm -rf /'` | 被黑名单拒绝，exit 2 |

## 5. 常见问题

**Q：报 `unknown policy key: xxx`？**
policy.toml 里写了不存在的键。对照 §3.2 或 `config/policy.example.toml` 修正。

**Q：connect / hosts 都正常但 exec/get/put 仍失败？**
先跑 `ssh-remote doctor <host>` 看 `result`（`ssh_binary`、`host_found`、`mux_enabled`、`probe` 等），再查 policy 或路径策略。

**Q：put 报 `remote path not in write allowlist`？**
目标路径不在白名单。要么换到白名单路径（如 `/tmp/`），要么按 §3 改 policy.toml 后重试。

**Q：exec 报 `connect`？**
ssh 层没通。用裸 `ssh prod-api` 手动排查（config 别名、密钥、跳板），CLI 只负责转发。

**Q：put 到 `~/xxx/` 报无法展开 `~`？**
CLI 需要先知道远端 home。检查目标机连接是否正常；仍不行就把白名单和路径都写成绝对路径。
