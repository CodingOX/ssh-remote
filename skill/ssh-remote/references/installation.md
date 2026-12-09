# 安装 ssh-remote

仅在未找到 `ssh-remote` 可执行文件时（macOS/Linux：`command -v ssh-remote`；Windows PowerShell：`Get-Command ssh-remote -ErrorAction SilentlyContinue`；CMD：`where ssh-remote`）读取本文件。Windows 用户优先推荐在 WSL 中按 Linux 安装运行以获得 `ControlMaster` 握手复用。

先确认系统 OpenSSH 客户端存在：

```bash
# macOS / Linux / WSL
command -v ssh
command -v scp
```

```powershell
# 原生 Windows PowerShell（推荐使用系统自带 OpenSSH：C:\Windows\System32\OpenSSH）
Get-Command ssh, scp
```

缺失时请用户按其操作系统安装 OpenSSH（Windows 10/11 可在「可选功能」中启用 OpenSSH 客户端）。不要猜测 Release URL、资产名或校验和，也不要使用 `curl | sh`。

## 优先：npm 全局安装

本机有 Node.js 18+ 时最快（无需 Go、无 `postinstall` 脚本，通过 `optionalDependencies` 拉取对应平台 Go 静态二进制，支持 macOS / Linux / WSL / Windows 与国内镜像；`@codingox/ssh-remote` `v0.3.0+` 已正式发布并带 provenance 溯源签名）：

```bash
npm install -g @codingox/ssh-remote
# 或
pnpm add -g @codingox/ssh-remote
ssh-remote version
```

## 备选（无 Node.js）：正式 Release 二进制

1. 在 `https://github.com/CodingOX/ssh-remote/releases` 确认用户指定的 Release 存在。
2. 从该 Release 页面选择与平台匹配的实际资产（若旧版 Release 尚未提供 Windows 资产，请跳至「npm 全局安装」「Go 安装」或「固定版本构建」）：
   - macOS Apple Silicon：`ssh-remote_<version>_darwin_arm64.tar.gz`
   - macOS Intel：`ssh-remote_<version>_darwin_amd64.tar.gz`
   - Linux x86_64：`ssh-remote_<version>_linux_amd64.tar.gz`
   - Linux ARM64：`ssh-remote_<version>_linux_arm64.tar.gz`
   - Windows x86_64：`ssh-remote_<version>_windows_amd64.zip`
   - Windows ARM64：`ssh-remote_<version>_windows_arm64.zip`
3. 同时下载该 Release 附带的 `SHA256SUMS`，仅校验实际选择的归档：
   - macOS：`shasum -a 256 -c -`
   - Linux / WSL：`sha256sum -c -`
   - Windows PowerShell：`(Get-FileHash <archive> -Algorithm SHA256).Hash` 与 `SHA256SUMS` 对应行比对
4. 解压后将 `ssh-remote`（Windows 为 `ssh-remote.exe`）放入用户 PATH，执行 `ssh-remote version` 验证。

若没有可验证的 Release 且本机无 Node.js，使用 Go 安装。

## 备选：Go 安装

需要 Go 1.22 或更高版本：

```bash
go install github.com/CodingOX/ssh-remote/cmd/ssh-remote@latest
```

安装后仍找不到命令时，将 `go env GOBIN`（非空时）或 `go env GOPATH` 下的 `bin` 目录加入 `PATH`，重开终端后验证：

```bash
ssh-remote version
```

## 固定版本构建

需要固定版本时，只从用户已核验的 tag 或 commit 构建：

```bash
git clone https://github.com/CodingOX/ssh-remote.git
cd ssh-remote
git checkout <verified-tag-or-commit>
# macOS / Linux / WSL：
go build -o bin/ssh-remote ./cmd/ssh-remote
./bin/ssh-remote version
# 原生 Windows PowerShell / CMD（必须带 .exe 后缀）：
# go build -o bin/ssh-remote.exe ./cmd/ssh-remote
# .\bin\ssh-remote.exe version
```

安装完 CLI 后，可直接运行内置引导向导一键完成环境检查、Skill 安装、`policy.toml` 与 `doctor` 验证：

```bash
ssh-remote init                              # 终端交互式四步引导
ssh-remote install-skill --list              # 查看支持的 Agent 目录与本机探测状态
ssh-remote install-skill --dry-run           # 预览增量同步计划（不落盘）
ssh-remote install-skill --target claude,codex --yes
```

> **原生 Windows 兼容提示**：CLI 在 Windows 上会自动关闭 `ControlMaster` 握手复用（`doctor` 中 `mux_enabled` 恒为 `false`，无需也无法在 `policy.toml` 中配置），且超时仅终止主 `ssh.exe`/`scp.exe` 进程。若需完整复用体验，请改用 WSL。
