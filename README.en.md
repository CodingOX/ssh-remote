# ssh-remote

[![npm version](https://img.shields.io/npm/v/@codingox/ssh-remote?logo=npm&color=cb3837)](https://www.npmjs.com/package/@codingox/ssh-remote)
[![GitHub Release](https://img.shields.io/github/v/release/CodingOX/ssh-remote?logo=github)](https://github.com/CodingOX/ssh-remote/releases)
[![Go Version](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](https://github.com/CodingOX/ssh-remote/blob/main/LICENSE)

[简体中文](https://github.com/CodingOX/ssh-remote/blob/main/README.md) | **English**

An **Agent Skill + thin Go CLI** wrapping your local OpenSSH client (`ssh` / `scp`) so AI coding agents can safely troubleshoot remote Linux/POSIX hosts, transfer small files, and run reviewed scripts using your existing `~/.ssh/config`.

## Why ssh-remote

Compared with letting an agent assemble raw `ssh`/`scp` commands or running a long-lived SSH MCP server (such as [`ssh-mcp`](https://github.com/tufantunc/ssh-mcp) or [`ssh-mcp-server`](https://github.com/classfang/ssh-mcp-server)), `ssh-remote` keeps operations simple, predictable, and safe:

- **Zero duplicate SSH setup**: Reuses your system `ssh`/`scp` binaries and `~/.ssh/config` (`ProxyJump`, keys, ports, `Include`). No embedded SSH stack, no password or private-key storage.
- **Not an MCP server**: Adds no persistent tool-schema context bloat. Every invocation writes **a single JSON object to `stdout`** with machine-readable exit codes (`0`–`6`) for reliable agent parsing.
- **Safety enforced in the CLI binary**: Command denylist/allowlist, read-only mode, remote and local path guards, output/file size caps, and hard timeouts are enforced in Go—not left to prompt instructions alone.
- **Handshake multiplexing without interactive sessions**: Uses OpenSSH `ControlMaster` on macOS, Linux, and WSL to reuse SSH handshakes per host while avoiding stateful PTY sessions (see [ADR-0003](https://github.com/CodingOX/ssh-remote/blob/main/docs/adr/0003-no-session-reuse-daily-ops.md)).
- **Embedded Skill & guided onboarding**: Bundles the version-matched Agent Skill and `policy.toml` template directly into the single binary via `go:embed`. Run `ssh-remote init` or `ssh-remote install-skill` to auto-detect 8 common agent directories and incrementally sync files without manual copying or version drift.

## Quick Start

### 1. Install the CLI

**Recommended: global install via npm or pnpm** (Node.js 18+, Go not required):

```bash
npm install -g @codingox/ssh-remote
# or with pnpm
pnpm add -g @codingox/ssh-remote

ssh-remote version
```

> **Note:** `@codingox/ssh-remote` distributes prebuilt static Go binaries via `optionalDependencies` across 6 targets (macOS / Linux / Windows × amd64 / arm64). It has **no `postinstall` script**, no `libc` restriction (works on both glibc and musl distros), works with strict `pnpm` and mirror registries, and ships with npm provenance attestations.

<details>
<summary>Alternative installs: GitHub Releases / go install / build from source</summary>

#### Prebuilt binaries from GitHub Releases (no Go or Node.js required)

Pick a published `vMAJOR.MINOR.PATCH` tag from [Releases](https://github.com/CodingOX/ssh-remote/releases), download the matching archive together with `SHA256SUMS`, and verify before installing:

```bash
# macOS / Linux / WSL example (adjust version and platform to match the release)
VERSION=v0.3.0
PLATFORM=darwin_arm64
ARCHIVE="ssh-remote_${VERSION}_${PLATFORM}.tar.gz"
curl -fLO "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/${ARCHIVE}"
curl -fLO "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/SHA256SUMS"
grep " ${ARCHIVE}$" SHA256SUMS | shasum -a 256 -c -    # On Linux use: sha256sum -c -
tar -xzf "${ARCHIVE}"
mkdir -p "${HOME}/.local/bin"
install -m 0755 "ssh-remote_${VERSION}_${PLATFORM}/ssh-remote" "${HOME}/.local/bin/ssh-remote"
"${HOME}/.local/bin/ssh-remote" version
```

```powershell
# Native Windows PowerShell (use windows_amd64 or windows_arm64 .zip)
$VERSION = "v0.3.0"
$PLATFORM = "windows_amd64"
$ARCHIVE = "ssh-remote_${VERSION}_${PLATFORM}.zip"
Invoke-WebRequest "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/${ARCHIVE}" -OutFile $ARCHIVE
Invoke-WebRequest "https://github.com/CodingOX/ssh-remote/releases/download/${VERSION}/SHA256SUMS" -OutFile SHA256SUMS
(Get-FileHash $ARCHIVE -Algorithm SHA256).Hash   # Compare against SHA256SUMS
Expand-Archive $ARCHIVE -DestinationPath .
# Move ssh-remote.exe into a directory on your PATH, then verify:
ssh-remote version
```

#### Install with Go (Go 1.22+)

```bash
go install github.com/CodingOX/ssh-remote/cmd/ssh-remote@latest
ssh-remote version
```

#### Build a pinned tag from source (Go 1.22+)

```bash
git clone https://github.com/CodingOX/ssh-remote.git
cd ssh-remote
git checkout v0.3.0
go build -o bin/ssh-remote ./cmd/ssh-remote
./bin/ssh-remote version
# Windows PowerShell / CMD (.exe suffix required):
# go build -o bin/ssh-remote.exe ./cmd/ssh-remote
# .\bin\ssh-remote.exe version
```

</details>

> **Prerequisite:** The OpenSSH client (`ssh` and `scp`) must be available on your machine. On Windows 10/11, enable the built-in **OpenSSH Client** optional feature.

### 2. Guided Setup & Agent Skill Install (Recommended)

The CLI binary embeds the exact matching [`skill/ssh-remote/`](https://github.com/CodingOX/ssh-remote/tree/main/skill/ssh-remote) bundle (`SKILL.md` and all 4 guides under `references/`) and `policy.toml` template via `go:embed`—**no manual repo clone or copy needed**. Syncing is file-incremental and never deletes extra user-customized files in the target directory.

**Option A: Guided 4-step onboarding wizard (recommended for first-time setup)**

`ssh-remote init` walks through: **1. Local OpenSSH (`ssh`/`scp`/`ControlMaster`) check -> 2. Agent Skill auto-detection & incremental install -> 3. Optional `policy.toml` generation (`keep` / `default` / `readonly`) -> 4. `~/.ssh/config` Host scan & optional `doctor` probe**:

```bash
# Interactive terminal wizard (prompts go to stderr; final single JSON goes to stdout)
ssh-remote init

# Preview the full plan without writing files or probing remote hosts
ssh-remote init --dry-run

# Non-interactive setup (e.g. install for Claude + Codex, enable read-only policy, probe host)
ssh-remote init --target claude,codex --policy-mode readonly --doctor prod-api --yes
```

Common `init` flags: `--target <ids>`, `--dir <path>`, `--policy-mode <keep|default|readonly>`, `--doctor <host>`, `--skip-skill`, `--skip-policy`, `--skip-doctor`, `--force` (allow overwriting an existing `policy.toml` in non-interactive mode), `--dry-run`, `--yes` / `-y`.

**Option B: Install or upgrade only the embedded Agent Skill**

```bash
ssh-remote install-skill                              # Interactive target picker & diff preview
ssh-remote install-skill --list                       # Inspect built-in targets & local detection status
ssh-remote install-skill --target claude,codex --dry-run
ssh-remote install-skill --target antigravity,cursor --yes
ssh-remote install-skill --dir /path/to/skills --yes  # Custom directory (auto-appends ssh-remote/)
```

Built-in detected agent targets:

| Target ID | Agent | Default Install Path |
| :--- | :--- | :--- |
| `agents` | Project-local (universal) | `<cwd>/.agents/skills/ssh-remote` |
| `claude` | Claude Code | `~/.claude/skills/ssh-remote` |
| `pi` | pi | `~/.pi/agent/skills/ssh-remote` |
| `codex` | Codex | `~/.codex/skills/ssh-remote` (honors `$CODEX_HOME`) |
| `gemini` | Gemini CLI | `~/.gemini/skills/ssh-remote` |
| `antigravity` | Antigravity | `~/.gemini/config/skills/ssh-remote` |
| `cursor` | Cursor | `~/.cursor/skills/ssh-remote` |
| `opencode` | OpenCode | `~/.config/opencode/skills/ssh-remote` (honors `$XDG_CONFIG_HOME`) |

> **Note:** Neither `init` nor `install-skill` is blocked by a missing or invalid `policy.toml`. Interactive prompts are written exclusively to `stderr`, while `stdout` still emits a single JSON object. In non-TTY environments (agents / scripts), pass `--list`, `--dry-run`, or `--yes` so the CLI never blocks.

### 3. Verify Your Setup

Once your target host is defined in `~/.ssh/config` (`%USERPROFILE%\.ssh\config` on Windows), run:

```bash
ssh-remote hosts                   # List non-wildcard Host aliases
ssh-remote doctor prod-api         # Check local ssh/scp, host config, policy, and connectivity
ssh-remote exec prod-api -- uptime # Run a read-only command and confirm ok: true
```

Both `result.ssh_binary` and `result.scp_binary` in `doctor` must be `true` before running remote actions. For key setup and `policy.toml` walkthroughs, see [Quickstart (zh-CN)](https://github.com/CodingOX/ssh-remote/blob/main/docs/quickstart.md).

## Usage & JSON Contract

### Subcommands

| Subcommand | Description |
| :--- | :--- |
| `ssh-remote init` | Guided 4-step onboarding: OpenSSH check, Skill install, `policy.toml` template, and optional `doctor` probe |
| `ssh-remote install-skill` | Install or incrementally update the embedded Agent Skill (`--list`, `--target`, `--dir`, `--dry-run`, `--yes`) |
| `ssh-remote version` | Print version JSON (does not load `policy.toml`) |
| `ssh-remote hosts` | List non-wildcard Host aliases and resolved connection fields from `~/.ssh/config` |
| `ssh-remote doctor <host>` | Verify local `ssh`/`scp`, Host resolution, policy validity, and optional probe |
| `ssh-remote policy` | Output the active effective policy snapshot |
| `ssh-remote exec <host> -- <command...>` | Run a simple remote command (args after `--` are joined with spaces) |
| `ssh-remote exec <host> --stdin` | Read the command verbatim from `stdin` to avoid local shell quoting issues |
| `ssh-remote get <host> <remote-path> [local-path]` | Download a small remote file locally |
| `ssh-remote put <host> <local-path> <remote-path>` | Upload a small local file into an allowed remote write path |

Global flags: `--config`, `--policy`, `--timeout`, `--workdir` (accepted before or after the subcommand; for `exec`, place them before `--`).

```bash
# Use --stdin with a single-quoted heredoc for quotes, SQL, pipes, or remote $VARs
ssh-remote exec prod-api --stdin <<'EOF'
psql -c 'SELECT name FROM pg_available_extensions'
EOF

# Equivalent in Windows PowerShell (\r\n is normalized to \n automatically):
# @'
# psql -c 'SELECT name FROM pg_available_extensions'
# '@ | ssh-remote exec prod-api --stdin

ssh-remote get prod-api /etc/nginx/nginx.conf /tmp/nginx.conf
ssh-remote put prod-api ./fix.sh /tmp/fix.sh
```

### JSON Envelope & Exit Codes

Except for `help` / `-h` / `--help` (written to `stderr`), every invocation outputs exactly one JSON object on `stdout` (`stderr` is for human diagnostics only):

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

| Exit Code | `error.code` | Meaning | `retriable` |
| :---: | :--- | :--- | :---: |
| `0` | `null` | Success | `false` |
| `1` | `usage` / `local_fs` | Invalid CLI usage or local filesystem error | `false` |
| `2` | `policy_denied` | Blocked by security policy | `false` |
| `3` | `remote_exit` | Remote command exited non-zero | `false` |
| `4` | `connect` / `timeout` | SSH connection failure or timeout | `true` |
| `5` | `internal` | Internal CLI or npm wrapper error | `false` |
| `6` | `remote_fs` | Connected, but remote path/permission/type error | `false` |

See the full schema in [`skill/ssh-remote/references/json-contract.md`](https://github.com/CodingOX/ssh-remote/blob/main/skill/ssh-remote/references/json-contract.md).

## Default Security Policy

Safe defaults are active even without a config file. Optional overrides live at `~/.config/ssh-remote/policy.toml` (`$XDG_CONFIG_HOME/ssh-remote/policy.toml` when set, or `%USERPROFILE%\.config\ssh-remote\policy.toml` on Windows); see [`config/policy.example.toml`](https://github.com/CodingOX/ssh-remote/blob/main/config/policy.example.toml).

| Policy | Key | Default / Behavior |
| :--- | :--- | :--- |
| Timeout | `command_timeout_ms` | `60s` (overridable via `--timeout`) |
| Output limit | `max_output_bytes` | `1 MiB` each for `stdout` / `stderr` (sets `meta.truncated = true`) |
| File size limit | `max_file_bytes` | `5 MiB` per file for `get` / `put` |
| Command length | `max_command_chars` | `5000` characters per command |
| Read-only mode | `read_only` | `false`; when `true`, denies `put` and restricts `exec` to a frozen read-only command set without shell control operators |
| Command guard | `command_denylist` / `command_allowlist` | Built-in high-risk denylist + hard-coded command-word blocks (`reboot`, `shutdown`, `halt`, `poweroff`, `eval`) |
| Remote `put` allowlist | `write_allowlist` | `/tmp/`, `~/agent-drop/` |
| Remote `get` denylist | `read_denylist` | `~/.ssh/`, `/etc/shadow`, `authorized_keys` (plus hard-coded block on any `/.ssh/`) |
| Local path denylist | `local_denylist` | `~/.ssh/` (plus hard-coded block preventing `get` from writing into `.git/`) |
| Audit log (optional) | `audit_log` | `""` (disabled); set a local path (`~/` supported) to append redacted JSONL with 10 MiB × 5 rotation |

> **Important:** `policy.toml` uses **strict validation** (unknown keys fail fast to catch typos). All list keys (`write_allowlist`, `command_denylist`, `command_allowlist`, `read_denylist`, `local_denylist`) **replace** the built-in defaults rather than appending—always include the defaults you want to keep, and verify with `ssh-remote policy`.

## Platform Support & Windows Limitations

On Windows, **running inside WSL as Linux is strongly recommended** for full functionality.

| Environment | Core Commands & Policy | `ControlMaster` Handshake Reuse | Process-Group Timeout Cleanup |
| :--- | :---: | :---: | :---: |
| macOS (`arm64` / `amd64`) | Supported | Supported | Supported |
| Linux / Windows WSL (`arm64` / `amd64`) | Supported | Supported | Supported |
| Native Windows (`amd64` / `arm64`) | Supported | Not supported (auto-disabled) | Kills main process only |

<details>
<summary>WSL SSH migration tips & native Windows limitations</summary>

- **Reusing Windows SSH config in WSL**: Copy `config` and keys from `C:\Users\<user>\.ssh\` into WSL `~/.ssh/`, strip CRLF (`sed -i 's/\r$//' ~/.ssh/config`), and set `chmod 700 ~/.ssh && chmod 600 ~/.ssh/config ~/.ssh/id_*`. Do not symlink or reference keys under `/mnt/c/...` (OpenSSH rejects `0777` key permissions).
- **Explicit native Windows limitations**:
  1. **No `ControlMaster` multiplexing**: Win32-OpenSSH does not support Unix domain socket multiplexing, so `ssh-remote` automatically disables it on Windows (`mux_enabled` is always `false` in `doctor`), and every call performs a fresh SSH handshake.
  2. **No full child-process-tree timeout kill**: Windows lacks POSIX `Setpgid`, so timeouts only kill the primary `ssh.exe`/`scp.exe` process; `ProxyJump` helper processes may linger briefly.
  3. **Remote targets must be Linux / POSIX**: Internal helpers rely on remote `$HOME`, `stat`, `mkdir -p`, and POSIX single-quoting.
  4. **Built-in Windows OpenSSH only**: Ensure `C:\Windows\System32\OpenSSH` precedes Git Bash / MSYS2 in `PATH`, otherwise MSYS2 `scp` may misinterpret `C:\...` drive prefixes as remote hostnames.
  5. **Shell & TTY differences**: PowerShell lacks `<<'EOF'`—pipe a here-string (`@'...'@ | ssh-remote exec <host> --stdin`) instead. In Git Bash (mintty), running `--stdin` without piped/redirected input blocks instead of failing immediately with a `usage` error.

</details>

## Development & Documentation

> **Note:** Deep-dive design docs (`docs/` and `CONTEXT.md`) are currently maintained in Simplified Chinese.

| Document | Scope |
| :--- | :--- |
| [Quickstart](https://github.com/CodingOX/ssh-remote/blob/main/docs/quickstart.md) | SSH key setup, `policy.toml` walkthrough, path-matching rules, and verification checklist |
| [Spec Baseline](https://github.com/CodingOX/ssh-remote/blob/main/docs/spec/s2-cli-skill.md) | S2 acceptance contract and Phase 2 roadmap (recursive transfers, per-host overrides, etc.) |
| [ADRs](https://github.com/CodingOX/ssh-remote/tree/main/docs/adr) | Architecture decisions (system OpenSSH wrapper, JSON contract, no interactive sessions) |
| [Handshake Reuse vs Session](https://github.com/CodingOX/ssh-remote/blob/main/docs/notes/connection-reuse-vs-session.md) | Why OpenSSH `ControlMaster` is not an interactive session |
| [Domain Glossary](https://github.com/CodingOX/ssh-remote/blob/main/CONTEXT.md) | Ubiquitous domain terms |

<details>
<summary>Repository layout & local test commands</summary>

```text
cmd/ssh-remote/     CLI entrypoint and flag parsing
internal/
  app/              hosts / doctor / policy / exec / get / put handlers
  setup/            guided 4-step init wizard and incremental multi-agent Skill installer
  policy/           policy loading, read-only / command / path guards, size & timeout caps
  runner/           system ssh / scp execution and cross-platform timeout cleanup
  response/         unified JSON envelope and exit-code mapping
  sshconfig/        OpenSSH Host alias and Include parser
  audit/            JSONL redacted audit log & rotation module (opt-in via policy.toml audit_log)
  version/          semantic version injection point
config/             example policy.toml and go:embed template export
docs/               quickstart, spec, ADRs, and design notes
npm/                @codingox/ssh-remote npm wrapper, staging/publishing scripts, and Node tests
skill/              installable Agent Skill (SKILL.md + references/ + go:embed export)
```

```bash
# Run Go and Node test suites
go test ./...
node --test npm/test/*.test.js

# Verify Windows cross-compilation tests on macOS / Linux
GOOS=windows GOARCH=amd64 go test -exec=true ./...
```

</details>

## License

[MIT](https://github.com/CodingOX/ssh-remote/blob/main/LICENSE)
