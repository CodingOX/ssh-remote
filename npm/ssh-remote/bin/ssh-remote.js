#!/usr/bin/env node
"use strict";

// ssh-remote npm 分发薄壳：定位对应平台的 Go 静态二进制并原样透传参数、stdio 与退出码。
// 运行时逻辑仍在 Go CLI 内强制执行，本脚本不解析业务参数也不触碰 SSH。

const { spawnSync } = require("node:child_process");
const path = require("node:path");

const EXIT_INTERNAL = 5;

const PLATFORMS = Object.freeze({
  "darwin:arm64": { pkg: "@codingox/ssh-remote-darwin-arm64", bin: "bin/ssh-remote" },
  "darwin:x64": { pkg: "@codingox/ssh-remote-darwin-x64", bin: "bin/ssh-remote" },
  "linux:arm64": { pkg: "@codingox/ssh-remote-linux-arm64", bin: "bin/ssh-remote" },
  "linux:x64": { pkg: "@codingox/ssh-remote-linux-x64", bin: "bin/ssh-remote" },
  "win32:arm64": { pkg: "@codingox/ssh-remote-win32-arm64", bin: "bin/ssh-remote.exe" },
  "win32:x64": { pkg: "@codingox/ssh-remote-win32-x64", bin: "bin/ssh-remote.exe" },
});

function readPackageVersion() {
  try {
    const pkg = require(path.join(__dirname, "..", "package.json"));
    return typeof pkg.version === "string" && pkg.version ? pkg.version : "dev";
  } catch {
    return "dev";
  }
}

// resolveBinary 根据当前 OS/CPU 查找对应平台子包中的 Go 可执行文件路径。
function resolveBinary(options = {}) {
  const platform = options.platform || process.platform;
  const arch = options.arch || process.arch;
  const resolve = options.resolve || require.resolve;

  const key = `${platform}:${arch}`;
  const entry = PLATFORMS[key];
  if (!entry) {
    return {
      error: `unsupported platform ${platform}/${arch}; supported: ${Object.keys(PLATFORMS).join(", ")}`,
    };
  }

  const target = `${entry.pkg}/${entry.bin}`;
  try {
    return { binaryPath: resolve(target), pkg: entry.pkg };
  } catch (err) {
    return {
      error:
        `missing platform package ${entry.pkg} for ${platform}/${arch} ` +
        `(reinstall without --omit=optional, or download from GitHub Releases): ${err.message}`,
      pkg: entry.pkg,
    };
  }
}

// emitWrapperError 维持 CLI 单一 JSON stdout 合同，避免包装层异常破坏 Agent 解析。
function emitWrapperError(message, streams = {}) {
  const stdout = streams.stdout || process.stdout;
  const stderr = streams.stderr || process.stderr;
  const envelope = {
    ok: false,
    action: "wrapper",
    retriable: false,
    error: {
      code: "internal",
      message,
    },
    meta: {
      version: readPackageVersion(),
      host: null,
      timeout_ms: 0,
    },
    result: null,
  };
  stdout.write(`${JSON.stringify(envelope)}\n`);
  stderr.write(`ssh-remote wrapper error: ${message}\n`);
  return EXIT_INTERNAL;
}

function run(argv = process.argv.slice(2), options = {}) {
  const resolved = resolveBinary(options);
  if (resolved.error) {
    return emitWrapperError(resolved.error, options);
  }

  const spawn = options.spawnSync || spawnSync;
  const res = spawn(resolved.binaryPath, argv, {
    stdio: "inherit",
    windowsHide: true,
  });

  if (res.error) {
    return emitWrapperError(`failed to execute ${resolved.binaryPath}: ${res.error.message}`, options);
  }
  if (typeof res.status === "number") {
    return res.status;
  }
  if (res.signal) {
    // 透传被信号终止语义（POSIX）；若无法转译则退回 internal 退出码
    if (options.killSelf !== false && process.platform !== "win32") {
      try {
        process.kill(process.pid, res.signal);
      } catch {
        return EXIT_INTERNAL;
      }
    }
    return EXIT_INTERNAL;
  }
  return EXIT_INTERNAL;
}

if (require.main === module) {
  process.exit(run());
}

module.exports = {
  EXIT_INTERNAL,
  PLATFORMS,
  resolveBinary,
  emitWrapperError,
  run,
};
