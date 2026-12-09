# ssh-remote AGENTS.md

## 定位与权威指针

- Go 1.22+ 单模块薄 CLI（封装系统 `ssh` / `scp`，非 MCP、非内嵌 SSH 栈），同仓维护交付给用户的运维 Skill（`skill/ssh-remote/`）。
- 领域术语：[CONTEXT.md](CONTEXT.md)；架构决策：[docs/adr/](docs/adr/)；契约基线：[docs/spec/s2-cli-skill.md](docs/spec/s2-cli-skill.md)；JSON/退出码速查：[skill/ssh-remote/references/json-contract.md](skill/ssh-remote/references/json-contract.md)。

## 核心命令（已核验）

- 全量单测（提交前必跑）：`go test ./...` 与 `node --test npm/test/*.test.js`
- 单包 / 单用例定向测试：`go test ./internal/policy -run TestXxx`
- Windows 交叉编译测试校验（对齐 CI 的 `windows-latest`）：
  - macOS / Linux：`GOOS=windows GOARCH=amd64 go test -exec=true ./...`
  - Windows PowerShell：直接运行 `go test ./...`
- 本地构建：
  - macOS / Linux：`go build -o bin/ssh-remote ./cmd/ssh-remote`
  - Windows PowerShell：`go build -o bin/ssh-remote.exe ./cmd/ssh-remote`
  - 带版本号构建（对齐 `.github/workflows/release.yml`）：`go build -trimpath -ldflags "-s -w -X github.com/CodingOX/ssh-remote/internal/version.Version=vX.Y.Z" -o bin/ssh-remote ./cmd/ssh-remote`
- 本地 npm 6+1 组装与干跑演练（基于 `dist/` 中的 6 平台归档）：
  - `node npm/scripts/stage.js --version vX.Y.Z --dist dist --out npm-stage`
  - `node npm/scripts/publish.js --stage npm-stage --dry-run --skip-exists-check`

## 架构、安全与跨平台红线

- **产品边界不可突破**（[ADR-0001](docs/adr/0001-skill-go-cli-system-openssh.md) / [0002](docs/adr/0002-cli-json-contract-and-policy-file.md) / [0003](docs/adr/0003-no-session-reuse-daily-ops.md)）：严禁引入内嵌 SSH 协议栈（如 `golang.org/x/crypto/ssh`）、MCP Server 模式、交互 PTY / 长驻 Session，或绕过黑名单的 `--insecure` 类 flag；文档与注释中不得把 `ControlMaster` 握手复用称为 Session。
- **JSON 合同与入口隔离**：除 `help` / `-h` / `--help` 写 `stderr` 外，所有调用的 `stdout` 必须始终且仅输出单个 JSON 对象；`version` 与 `help` 不得加载 `policy.toml`（避免坏配置阻断排障）。
- **策略硬安全网**：`policy.toml` 采用严格校验（未知键报错）且列表键为覆盖式替换；远端 `/.ssh/` 拒读、本机 `.git/` 禁写与 `invokedDenyWords` 命令位拦截属于硬编码安全网，不得被配置静默关闭。
- **跨平台路径与进程清理**：
  - 远端目标机一律按 POSIX 语义处理，必须使用 `path` / `cleanPOSIXPath`（`internal/policy/policy.go`），**严禁**对远端路径使用 `filepath.Clean` / `filepath.Dir`。
  - 本机路径在 Windows 上大小写不敏感，路径黑名单校验必须保留 `caseInsensitive` 折叠逻辑。
  - Windows 上自动禁用 `ControlMaster`（`controlMuxArgsForOS`），进程组超时清理按 `//go:build !windows`（`internal/runner/proc_unix.go`）与 `//go:build windows`（`internal/runner/proc_windows.go`）分文件维护。
- **可选审计日志**：`internal/audit/` 通过 `policy.toml` 的 `audit_log` 键（默认空即关闭）接入 CLI 统一出口接缝，记录策略受控子命令的脱敏 JSONL（10 MiB × 5 份惰性轮转）；写入失败仅警告 `stderr`，绝不破坏 `stdout` 单 JSON 合同。

## 必须成对同步的契约面

- **增改 `policy.toml` 键**：须同步 `internal/policy/policy.go`（`Policy` 结构体 + `Snapshot` 结构体与方法；未知键校验已由 `go-toml/v2` `DisallowUnknownFields` 自动覆盖）、`config/policy.example.toml`、`skill/ssh-remote/references/configuration.md` 与 `docs/quickstart.md`。
- **增改子命令、flag、JSON 字段或退出码**：须同步 `cmd/ssh-remote/main.go`（含 `helpText()`）、`skill/ssh-remote/SKILL.md`、`skill/ssh-remote/references/json-contract.md` 与 `README.md`。
- **增改 npm 平台矩阵或包 Scope**：须同步 `npm/ssh-remote/package.json`、`npm/ssh-remote/bin/ssh-remote.js` 与 `npm/scripts/platforms.js`（由 `npm/test/wrapper.test.js` 强校验一致性）。
- **同步外部 Skill 副本**：改动 `skill/ssh-remote/` 后，若需同步到外部 Skill 仓库（如 `skills-hub`）或本机 `.gemini/config/skills/ssh-remote`，**只能按文件增量同步**，严禁整目录覆盖以免冲掉外部定制规则。
- **文档锚点**：`docs/quickstart.md` 跨文档引用了 `README.md#平台支持与-windows-限制`，修改 `README.md` 该标题时须保留或同步更新锚点。

## 发布与 Git 约定

- 仓库远端仅 `origin`（GitHub `CodingOX/ssh-remote`）。
- 推送 `v*` tag 会触发 `.github/workflows/release.yml`（`ubuntu-latest` Go+Node 单测、`windows-latest` Go 单测、6 平台 GitHub Release 及 `@codingox/ssh-remote` 6+1 npm 包发布），Tag **必须**严格匹配 `^v[0-9]+\.[0-9]+\.[0-9]+$`。
- **npm 发布鉴权与顺序护栏**：`v0.3.0` 起已发布主包 `@codingox/ssh-remote` 与 6 个平台子包（无 `postinstall`、无 `libc` 限制、启用 `--provenance --access public`）。`publish-npm` Job 仅在仓库存在 `NPM_TOKEN` Secret 时写入临时 `NPM_CONFIG_USERCONFIG`；给 7 个包绑定 GitHub Actions OIDC Trusted Publishing（`CodingOX/ssh-remote` + `release.yml`）并删除 `NPM_TOKEN` 后，零改动自动切为无长期密钥的 OIDC 发布。`npm/scripts/publish.js` 强制先发 6 子包后发主包，且内置 `npm view` 幂等跳过与失败即止保护。
- 切勿提交本地构建产物 `bin/`、`dist/`、`npm-stage/`、`*.exe`、`policy.local.toml` 及任何 SSH 私钥文件（见 `.gitignore`）。
