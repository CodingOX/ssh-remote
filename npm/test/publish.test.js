"use strict";

const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");

const { MAIN_PACKAGE_NAME, PLATFORMS, archiveBaseDirFor, archiveNameFor } = require("../scripts/platforms.js");
const { stagePackages } = require("../scripts/stage.js");
const { publishPackages, validateManifestAndPackages, parseArgs } = require("../scripts/publish.js");

const REPO_ROOT = path.resolve(__dirname, "..", "..");

function createStagedFixture(version = "v0.3.0") {
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), "ssh-remote-publish-test-"));
  const distDir = path.join(workDir, "dist");
  const stageDir = path.join(workDir, "stage");
  const tmpArchives = path.join(workDir, "tmp");
  fs.mkdirSync(distDir, { recursive: true });
  fs.mkdirSync(tmpArchives, { recursive: true });

  for (const p of PLATFORMS) {
    const baseDir = archiveBaseDirFor(version, p);
    const fullDir = path.join(tmpArchives, baseDir);
    fs.mkdirSync(fullDir, { recursive: true });
    fs.writeFileSync(path.join(fullDir, p.bin), `bin-${p.key}`, "utf8");
    const archivePath = path.join(distDir, archiveNameFor(version, p));
    if (p.archiveExt === "tar.gz") {
      const res = spawnSync("tar", ["-C", tmpArchives, "-czf", archivePath, baseDir], { encoding: "utf8" });
      assert.equal(res.status, 0, res.stderr);
    } else {
      const res = spawnSync("zip", ["-rq", archivePath, baseDir], { cwd: tmpArchives, encoding: "utf8" });
      assert.equal(res.status, 0, res.stderr);
    }
  }

  stagePackages({
    version,
    distDir,
    outDir: stageDir,
    repoRoot: REPO_ROOT,
  });

  return {
    workDir,
    stageDir,
    cleanup() {
      fs.rmSync(workDir, { recursive: true, force: true });
    },
  };
}

test("publishPackages publishes all 6 platform packages before main package with provenance", () => {
  const fixture = createStagedFixture("v0.3.0");
  try {
    const calls = [];
    const logs = [];
    const { version, results } = publishPackages({
      stageDir: fixture.stageDir,
      provenance: true,
      registry: "https://registry.npmjs.org",
      log: (line) => logs.push(line),
      runCommand(cmd, args, opts) {
        calls.push({ cmd, args, cwd: opts.cwd });
        if (args[0] === "view") {
          return {
            status: 1,
            stdout: JSON.stringify({ error: { code: "E404", summary: "Not found" } }),
            stderr: "",
          };
        }
        return { status: 0, stdout: "+ published", stderr: "" };
      },
    });

    assert.equal(version, "0.3.0");
    assert.equal(results.length, 7);
    assert.deepEqual(
      results.map((r) => r.name),
      [...PLATFORMS.map((p) => p.pkg), MAIN_PACKAGE_NAME]
    );
    assert.ok(results.every((r) => r.status === "published"));

    const publishCalls = calls.filter((c) => c.args[0] === "publish");
    assert.equal(publishCalls.length, 7);
    for (const c of publishCalls) {
      assert.deepEqual(c.args, [
        "publish",
        "--access",
        "public",
        "--provenance",
        "--registry",
        "https://registry.npmjs.org",
      ]);
    }
    assert.equal(path.basename(publishCalls[6].cwd), "main");
    assert.equal(logs.length, 7);
  } finally {
    fixture.cleanup();
  }
});

test("publishPackages skips already-published versions idempotently and supports dry-run", () => {
  const fixture = createStagedFixture("v0.3.0");
  try {
    const alreadyPublished = new Set([
      PLATFORMS[0].pkg,
      PLATFORMS[1].pkg,
      PLATFORMS[2].pkg,
    ]);
    const publishedOrder = [];

    const { results } = publishPackages({
      stageDir: fixture.stageDir,
      dryRun: true,
      log: () => {},
      runCommand(_cmd, args, opts) {
        if (args[0] === "view") {
          const spec = args[1]; // @codingox/ssh-remote-xxx@0.3.0
          const pkgName = spec.slice(0, spec.lastIndexOf("@"));
          if (alreadyPublished.has(pkgName)) {
            return { status: 0, stdout: '"0.3.0"\n', stderr: "" };
          }
          if (pkgName === PLATFORMS[3].pkg) {
            // 模拟 npm 对包存在但版本不存在时返回 status=0 与空输出
            return { status: 0, stdout: "", stderr: "" };
          }
          return { status: 1, stdout: "", stderr: "npm error code E404" };
        }
        assert.ok(args.includes("--dry-run"));
        const pkgJson = JSON.parse(fs.readFileSync(path.join(opts.cwd, "package.json"), "utf8"));
        publishedOrder.push(pkgJson.name);
        return { status: 0, stdout: "", stderr: "" };
      },
    });

    assert.deepEqual(
      results.map((r) => r.status),
      ["skipped", "skipped", "skipped", "dry-run", "dry-run", "dry-run", "dry-run"]
    );
    assert.deepEqual(publishedOrder, [
      PLATFORMS[3].pkg,
      PLATFORMS[4].pkg,
      PLATFORMS[5].pkg,
      MAIN_PACKAGE_NAME,
    ]);
  } finally {
    fixture.cleanup();
  }
});

test("publishPackages fails fast on platform publish failure and never publishes main package", () => {
  const fixture = createStagedFixture("v0.3.0");
  try {
    const published = [];
    assert.throws(
      () =>
        publishPackages({
          stageDir: fixture.stageDir,
          skipExistsCheck: true,
          log: () => {},
          runCommand(_cmd, args, opts) {
            assert.equal(args[0], "publish");
            const pkgJson = JSON.parse(fs.readFileSync(path.join(opts.cwd, "package.json"), "utf8"));
            published.push(pkgJson.name);
            if (pkgJson.name === PLATFORMS[1].pkg) {
              return { status: 1, stdout: "", stderr: "E403 Forbidden" };
            }
            return { status: 0, stdout: "", stderr: "" };
          },
        }),
      /failed to publish @codingox\/ssh-remote-darwin-x64@0\.3\.0.*E403 Forbidden/
    );

    assert.deepEqual(published, [PLATFORMS[0].pkg, PLATFORMS[1].pkg]);
    assert.equal(published.includes(MAIN_PACKAGE_NAME), false);
  } finally {
    fixture.cleanup();
  }
});

test("publishPackages aborts on non-404 registry check errors instead of guessing unpublished", () => {
  const fixture = createStagedFixture("v0.3.0");
  try {
    let publishCalled = false;
    assert.throws(
      () =>
        publishPackages({
          stageDir: fixture.stageDir,
          log: () => {},
          runCommand(_cmd, args) {
            if (args[0] === "view") {
              return { status: 1, stdout: "", stderr: "npm error code E401 Unauthorized" };
            }
            publishCalled = true;
            return { status: 0, stdout: "", stderr: "" };
          },
        }),
      /unable to verify whether .* is already published.*E401 Unauthorized/
    );
    assert.equal(publishCalled, false);
  } finally {
    fixture.cleanup();
  }
});

test("validateManifestAndPackages rejects tampered order and mismatched optionalDependencies", () => {
  const fixture = createStagedFixture("v0.3.0");
  try {
    // 1) 篡改顺序：把主包移到前面
    const manifestPath = path.join(fixture.stageDir, "manifest.json");
    const originalManifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
    const badOrder = {
      ...originalManifest,
      packages: [originalManifest.packages[6], ...originalManifest.packages.slice(0, 6)],
    };
    fs.writeFileSync(manifestPath, JSON.stringify(badOrder, null, 2), "utf8");
    assert.throws(() => validateManifestAndPackages(fixture.stageDir), /publish order violation/);

    // 恢复 manifest，改为篡改主包 optionalDependencies 版本
    fs.writeFileSync(manifestPath, JSON.stringify(originalManifest, null, 2), "utf8");
    const mainPkgPath = path.join(fixture.stageDir, "main", "package.json");
    const mainPkg = JSON.parse(fs.readFileSync(mainPkgPath, "utf8"));
    mainPkg.optionalDependencies[PLATFORMS[0].pkg] = "0.2.9";
    fs.writeFileSync(mainPkgPath, JSON.stringify(mainPkg, null, 2), "utf8");
    assert.throws(() => validateManifestAndPackages(fixture.stageDir), /optionalDependencies.*must equal 0\.3\.0/);
  } finally {
    fixture.cleanup();
  }
});

test("publish parseArgs parses boolean/value flags and rejects unknown args", () => {
  const parsed = parseArgs([
    "--stage",
    "npm-stage",
    "--dry-run",
    "--provenance",
    "--skip-exists-check",
    "--tag",
    "next",
    "--registry",
    "https://registry.npmjs.org",
  ]);
  assert.deepEqual(parsed, {
    stageDir: "npm-stage",
    dryRun: true,
    provenance: true,
    skipExistsCheck: true,
    tag: "next",
    registry: "https://registry.npmjs.org",
  });
  assert.throws(() => parseArgs(["--bad"]), /unknown argument/);
  assert.throws(() => parseArgs(["--stage"]), /requires a value/);
});
