"use strict";

const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");

const wrapper = require("../ssh-remote/bin/ssh-remote.js");
const mainPkg = require("../ssh-remote/package.json");
const { MAIN_PACKAGE_NAME, PLATFORMS } = require("../scripts/platforms.js");

const WRAPPER_PATH = path.resolve(__dirname, "..", "ssh-remote", "bin", "ssh-remote.js");

function makeBufferStream() {
  let content = "";
  return {
    write(chunk) {
      content += String(chunk);
    },
    read() {
      return content;
    },
  };
}

test("wrapper PLATFORMS, main package.json, and scripts/platforms.js stay in sync", () => {
  assert.equal(mainPkg.name, MAIN_PACKAGE_NAME);
  assert.equal(Object.keys(wrapper.PLATFORMS).length, PLATFORMS.length);
  assert.equal(Object.keys(mainPkg.optionalDependencies).length, PLATFORMS.length);

  for (const p of PLATFORMS) {
    assert.deepEqual(wrapper.PLATFORMS[p.key], {
      pkg: p.pkg,
      bin: p.binRelPath,
    });
    assert.ok(
      Object.prototype.hasOwnProperty.call(mainPkg.optionalDependencies, p.pkg),
      `missing optionalDependency ${p.pkg}`
    );
  }
});

test("resolveBinary maps all 6 supported platforms to @codingox scoped packages", () => {
  for (const p of PLATFORMS) {
    const resolvedTargets = [];
    const res = wrapper.resolveBinary({
      platform: p.os,
      arch: p.cpu,
      resolve(target) {
        resolvedTargets.push(target);
        return `/fake/node_modules/${target}`;
      },
    });
    assert.equal(res.error, undefined);
    assert.equal(res.pkg, p.pkg);
    assert.equal(res.binaryPath, `/fake/node_modules/${p.pkg}/${p.binRelPath}`);
    assert.deepEqual(resolvedTargets, [`${p.pkg}/${p.binRelPath}`]);
  }
});

test("resolveBinary returns clear error on unsupported platform or missing optional package", () => {
  const unsupported = wrapper.resolveBinary({ platform: "freebsd", arch: "x64" });
  assert.match(unsupported.error, /unsupported platform freebsd\/x64/);

  const missing = wrapper.resolveBinary({
    platform: "linux",
    arch: "x64",
    resolve() {
      const err = new Error("Cannot find module '@codingox/ssh-remote-linux-x64/bin/ssh-remote'");
      err.code = "MODULE_NOT_FOUND";
      throw err;
    },
  });
  assert.equal(missing.pkg, "@codingox/ssh-remote-linux-x64");
  assert.match(missing.error, /missing platform package @codingox\/ssh-remote-linux-x64/);
  assert.match(missing.error, /--omit=optional/);
});

test("emitWrapperError keeps single-JSON stdout contract and exits with code 5", () => {
  const stdout = makeBufferStream();
  const stderr = makeBufferStream();
  const code = wrapper.emitWrapperError("binary missing", { stdout, stderr });

  assert.equal(code, wrapper.EXIT_INTERNAL);
  assert.equal(code, 5);

  const lines = stdout.read().trim().split("\n");
  assert.equal(lines.length, 1);
  const parsed = JSON.parse(lines[0]);
  assert.deepEqual(parsed, {
    ok: false,
    action: "wrapper",
    retriable: false,
    error: {
      code: "internal",
      message: "binary missing",
    },
    meta: {
      version: mainPkg.version,
      host: null,
      timeout_ms: 0,
    },
    result: null,
  });
  assert.match(stderr.read(), /ssh-remote wrapper error: binary missing/);
});

test("run forwards argv, stdio, exit codes, spawn errors, and signals", () => {
  let captured = null;
  const okCode = wrapper.run(["exec", "prod-api", "--", "uptime"], {
    platform: "linux",
    arch: "x64",
    resolve: () => "/fake/bin/ssh-remote",
    spawnSync(bin, args, opts) {
      captured = { bin, args, opts };
      return { status: 0 };
    },
  });
  assert.equal(okCode, 0);
  assert.deepEqual(captured, {
    bin: "/fake/bin/ssh-remote",
    args: ["exec", "prod-api", "--", "uptime"],
    opts: { stdio: "inherit", windowsHide: true },
  });

  const policyCode = wrapper.run(["put", "prod-api", "./a", "/etc/a"], {
    platform: "linux",
    arch: "x64",
    resolve: () => "/fake/bin/ssh-remote",
    spawnSync: () => ({ status: 2 }),
  });
  assert.equal(policyCode, 2);

  const stdout = makeBufferStream();
  const stderr = makeBufferStream();
  const spawnErrCode = wrapper.run(["version"], {
    platform: "linux",
    arch: "x64",
    resolve: () => "/fake/bin/ssh-remote",
    spawnSync: () => ({ error: new Error("EACCES: permission denied") }),
    stdout,
    stderr,
  });
  assert.equal(spawnErrCode, 5);
  assert.equal(JSON.parse(stdout.read()).error.code, "internal");
  assert.match(JSON.parse(stdout.read()).error.message, /EACCES/);

  const sigCode = wrapper.run(["version"], {
    platform: "linux",
    arch: "x64",
    resolve: () => "/fake/bin/ssh-remote",
    spawnSync: () => ({ status: null, signal: "SIGTERM" }),
    killSelf: false,
  });
  assert.equal(sigCode, 5);
});

test("end-to-end child process forwards argv, stdin, stdout, stderr, and non-zero exit code", () => {
  const currentKey = `${process.platform}:${process.arch}`;
  const currentPlatform = PLATFORMS.find((p) => p.key === currentKey);
  assert.ok(currentPlatform, `current platform ${currentKey} must be supported`);

  const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "ssh-remote-wrapper-e2e-"));
  try {
    const pkgDir = path.join(tmpRoot, "pkg");
    const wrapperCopy = path.join(pkgDir, "bin", "ssh-remote.js");
    const platformDir = path.join(pkgDir, "node_modules", ...currentPlatform.pkg.split("/"));
    const fakeBin = path.join(platformDir, currentPlatform.binRelPath);

    fs.mkdirSync(path.dirname(wrapperCopy), { recursive: true });
    fs.mkdirSync(path.dirname(fakeBin), { recursive: true });
    fs.copyFileSync(WRAPPER_PATH, wrapperCopy);
    fs.copyFileSync(path.resolve(__dirname, "..", "ssh-remote", "package.json"), path.join(pkgDir, "package.json"));
    fs.writeFileSync(
      path.join(platformDir, "package.json"),
      JSON.stringify({ name: currentPlatform.pkg, version: "0.0.0-dev" }),
      "utf8"
    );

    if (process.platform === "win32") {
      // Windows 场景直接跳过 POSIX shebang 桩脚本，由上面的单元测试覆盖透传逻辑
      return;
    }

    const fakeScript = [
      `#!${process.execPath}`,
      "const fs = require('node:fs');",
      "const stdinText = fs.readFileSync(0, 'utf8');",
      "process.stderr.write('diag-stderr\\n');",
      "process.stdout.write(JSON.stringify({ argv: process.argv.slice(2), stdin: stdinText }) + '\\n');",
      "const exitArg = process.argv.find((a) => a.startsWith('--fake-exit='));",
      "process.exit(exitArg ? Number(exitArg.split('=')[1]) : 0);",
      "",
    ].join("\n");
    fs.writeFileSync(fakeBin, fakeScript, "utf8");
    fs.chmodSync(fakeBin, 0o755);

    const okRes = spawnSync(
      process.execPath,
      [wrapperCopy, "exec", "prod-api", "--stdin", "--note", "hello 'world'"],
      { input: "SELECT 'ok';\n", encoding: "utf8" }
    );
    assert.equal(okRes.status, 0);
    assert.equal(okRes.stderr, "diag-stderr\n");
    assert.deepEqual(JSON.parse(okRes.stdout), {
      argv: ["exec", "prod-api", "--stdin", "--note", "hello 'world'"],
      stdin: "SELECT 'ok';\n",
    });

    const exit2Res = spawnSync(
      process.execPath,
      [wrapperCopy, "--fake-exit=2"],
      { input: "", encoding: "utf8" }
    );
    assert.equal(exit2Res.status, 2);

    // 删除平台子包，验证真实运行时仍遵守单 JSON stdout 合同并返回退出码 5
    fs.rmSync(path.join(pkgDir, "node_modules"), { recursive: true, force: true });
    const missingRes = spawnSync(process.execPath, [wrapperCopy, "version"], {
      encoding: "utf8",
    });
    assert.equal(missingRes.status, 5);
    const parsedErr = JSON.parse(missingRes.stdout.trim());
    assert.equal(parsedErr.ok, false);
    assert.equal(parsedErr.error.code, "internal");
    assert.match(parsedErr.error.message, new RegExp(currentPlatform.pkg.replace("/", "\\/")));
  } finally {
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  }
});
