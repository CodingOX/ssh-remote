"use strict";

const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");

const {
  MAIN_PACKAGE_NAME,
  PLATFORMS,
  archiveBaseDirFor,
  archiveNameFor,
  normalizeReleaseVersion,
} = require("../scripts/platforms.js");
const { stagePackages, parseArgs } = require("../scripts/stage.js");

const REPO_ROOT = path.resolve(__dirname, "..", "..");

function createFakeDist(distDir, tag, options = {}) {
  const { skipKey = "", emptyKey = "", corruptBinaryPathKey = "" } = options;
  fs.mkdirSync(distDir, { recursive: true });

  const stagingTmp = fs.mkdtempSync(path.join(os.tmpdir(), "ssh-remote-fake-dist-"));
  try {
    for (const p of PLATFORMS) {
      if (p.key === skipKey) {
        continue;
      }
      const baseDirName = archiveBaseDirFor(tag, p);
      const baseDir = path.join(stagingTmp, baseDirName);
      fs.mkdirSync(baseDir, { recursive: true });

      const binName = p.key === corruptBinaryPathKey ? "wrong-name" : p.bin;
      const binContent = p.key === emptyKey ? "" : `fake-binary-${p.key}-${tag}\n`;
      const binPath = path.join(baseDir, binName);
      fs.writeFileSync(binPath, binContent, "utf8");
      if (p.os !== "win32") {
        fs.chmodSync(binPath, 0o755);
      }

      const archivePath = path.join(distDir, archiveNameFor(tag, p));
      if (p.archiveExt === "tar.gz") {
        const res = spawnSync("tar", ["-C", stagingTmp, "-czf", archivePath, baseDirName], {
          encoding: "utf8",
        });
        assert.equal(res.status, 0, `tar failed: ${res.stderr}`);
      } else {
        const res = spawnSync("zip", ["-rq", archivePath, baseDirName], {
          cwd: stagingTmp,
          encoding: "utf8",
        });
        assert.equal(res.status, 0, `zip failed: ${res.stderr}`);
      }
    }
  } finally {
    fs.rmSync(stagingTmp, { recursive: true, force: true });
  }
}

test("normalizeReleaseVersion accepts vX.Y.Z and X.Y.Z and rejects invalid formats", () => {
  assert.deepEqual(normalizeReleaseVersion("v0.3.0"), { tag: "v0.3.0", version: "0.3.0" });
  assert.deepEqual(normalizeReleaseVersion("1.2.3"), { tag: "v1.2.3", version: "1.2.3" });
  assert.throws(() => normalizeReleaseVersion("v0.3.0-rc.1"), /invalid release version/);
  assert.throws(() => normalizeReleaseVersion("latest"), /invalid release version/);
  assert.throws(() => normalizeReleaseVersion(""), /invalid release version/);
});

test("stagePackages builds 6 platform packages + main package with exact versions and no libc", () => {
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "ssh-remote-stage-test-"));
  try {
    const distDir = path.join(workDir, "dist");
    const outDir = path.join(workDir, "out");
    createFakeDist(distDir, "v0.3.0");

    // 预置残留文件，验证每次 stage 前都会清理旧目录
    fs.mkdirSync(outDir, { recursive: true });
    fs.writeFileSync(path.join(outDir, "stale.txt"), "old", "utf8");

    const manifest = stagePackages({
      version: "v0.3.0",
      distDir,
      outDir,
      repoRoot: REPO_ROOT,
    });

    assert.equal(fs.existsSync(path.join(outDir, "stale.txt")), false);
    assert.equal(manifest.tag, "v0.3.0");
    assert.equal(manifest.version, "0.3.0");
    assert.equal(manifest.packages.length, 7);

    // 前 6 个必须是平台子包，最后 1 个必须是主包
    for (let i = 0; i < PLATFORMS.length; i += 1) {
      const entry = manifest.packages[i];
      const expected = PLATFORMS[i];
      assert.equal(entry.role, "platform");
      assert.equal(entry.name, expected.pkg);

      const pkgDir = path.join(outDir, entry.dir);
      const pkgJson = JSON.parse(fs.readFileSync(path.join(pkgDir, "package.json"), "utf8"));
      assert.equal(pkgJson.name, expected.pkg);
      assert.equal(pkgJson.version, "0.3.0");
      assert.deepEqual(pkgJson.os, [expected.os]);
      assert.deepEqual(pkgJson.cpu, [expected.cpu]);
      assert.equal(pkgJson.libc, undefined);
      assert.equal(pkgJson.bin, undefined);
      assert.equal(pkgJson.scripts, undefined);
      assert.equal(pkgJson.preferUnplugged, true);
      assert.equal(pkgJson.publishConfig.access, "public");
      assert.equal(pkgJson.repository.url, "git+https://github.com/CodingOX/ssh-remote.git");
      assert.deepEqual(pkgJson.files, [expected.binRelPath, "README.md", "LICENSE"]);

      const stagedBin = path.join(pkgDir, expected.binRelPath);
      assert.equal(
        fs.readFileSync(stagedBin, "utf8"),
        `fake-binary-${expected.key}-v0.3.0\n`
      );
      if (process.platform !== "win32" && expected.os !== "win32") {
        const mode = fs.statSync(stagedBin).mode & 0o777;
        assert.equal(mode & 0o111, 0o111, `${expected.pkg} binary must be executable`);
      }
      assert.ok(fs.existsSync(path.join(pkgDir, "README.md")));
      assert.ok(fs.existsSync(path.join(pkgDir, "LICENSE")));
    }

    const mainEntry = manifest.packages[6];
    assert.equal(mainEntry.role, "main");
    assert.equal(mainEntry.name, MAIN_PACKAGE_NAME);
    const mainDir = path.join(outDir, mainEntry.dir);
    const mainPkg = JSON.parse(fs.readFileSync(path.join(mainDir, "package.json"), "utf8"));
    assert.equal(mainPkg.name, MAIN_PACKAGE_NAME);
    assert.equal(mainPkg.version, "0.3.0");
    assert.equal(mainPkg.scripts, undefined);
    for (const p of PLATFORMS) {
      assert.equal(mainPkg.optionalDependencies[p.pkg], "0.3.0");
    }
    assert.ok(fs.existsSync(path.join(mainDir, "bin", "ssh-remote.js")));
    assert.ok(fs.existsSync(path.join(mainDir, "README.md")));
    assert.ok(fs.existsSync(path.join(mainDir, "LICENSE")));
    if (process.platform !== "win32") {
      const mode = fs.statSync(path.join(mainDir, "bin", "ssh-remote.js")).mode & 0o777;
      assert.equal(mode & 0o111, 0o111, "wrapper script must be executable");
    }
  } finally {
    fs.rmSync(workDir, { recursive: true, force: true });
  }
});

test("stagePackages rejects missing archives, empty binaries, wrong layout, and unsafe outDir", () => {
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "ssh-remote-stage-err-"));
  try {
    const missingDist = path.join(workDir, "missing");
    createFakeDist(missingDist, "v0.3.0", { skipKey: "win32:arm64" });
    assert.throws(
      () =>
        stagePackages({
          version: "v0.3.0",
          distDir: missingDist,
          outDir: path.join(workDir, "out-missing"),
          repoRoot: REPO_ROOT,
        }),
      /missing release archive\(s\).*ssh-remote_v0\.3\.0_windows_arm64\.zip/
    );

    const emptyDist = path.join(workDir, "empty-bin");
    createFakeDist(emptyDist, "v0.3.0", { emptyKey: "linux:x64" });
    assert.throws(
      () =>
        stagePackages({
          version: "v0.3.0",
          distDir: emptyDist,
          outDir: path.join(workDir, "out-empty"),
          repoRoot: REPO_ROOT,
        }),
      /extracted binary is empty/
    );

    const corruptDist = path.join(workDir, "corrupt-layout");
    createFakeDist(corruptDist, "v0.3.0", { corruptBinaryPathKey: "darwin:arm64" });
    assert.throws(
      () =>
        stagePackages({
          version: "v0.3.0",
          distDir: corruptDist,
          outDir: path.join(workDir, "out-corrupt"),
          repoRoot: REPO_ROOT,
        }),
      /missing extracted binary/
    );

    assert.throws(
      () =>
        stagePackages({
          version: "v0.3.0",
          distDir: missingDist,
          outDir: REPO_ROOT,
          repoRoot: REPO_ROOT,
        }),
      /refusing to clean repoRoot/
    );
    assert.throws(
      () =>
        stagePackages({
          version: "v0.3.0",
          distDir: missingDist,
          outDir: missingDist,
          repoRoot: REPO_ROOT,
        }),
      /refusing to clean distDir/
    );
  } finally {
    fs.rmSync(workDir, { recursive: true, force: true });
  }
});

test("stage parseArgs rejects unknown arguments and missing values", () => {
  assert.throws(() => parseArgs(["--unknown"]), /unknown argument/);
  assert.throws(() => parseArgs(["--version"]), /requires a value/);
  assert.throws(() => parseArgs(["--version", "--dist", "d"]), /requires a value/);
});
