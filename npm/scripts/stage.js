#!/usr/bin/env node
"use strict";

// 从 Go Release 构建产出的 6 平台 dist 归档组装待发布的 npm 目录：
// - 6 个平台子包（@codingox/ssh-remote-<os>-<cpu>），不含 libc 与 postinstall
// - 1 个主包（@codingox/ssh-remote），optionalDependencies 精确锁定同版本
// - 1 份 manifest.json，固化「先 6 子包、后主包」发布顺序供 publish.js 消费

const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const {
  MAIN_PACKAGE_NAME,
  PLATFORMS,
  normalizeReleaseVersion,
  archiveBaseDirFor,
  archiveNameFor,
} = require("./platforms");

const DEFAULT_REPO_ROOT = path.resolve(__dirname, "..", "..");

function assertRegularFile(filePath, label) {
  let stat;
  try {
    stat = fs.statSync(filePath);
  } catch (err) {
    throw new Error(`missing ${label}: ${filePath} (${err.message})`);
  }
  if (!stat.isFile()) {
    throw new Error(`${label} is not a regular file: ${filePath}`);
  }
  return stat;
}

function assertSafeOutDir(outDir, repoRoot, distDir) {
  const resolvedOut = path.resolve(outDir);
  const resolvedRoot = path.resolve(repoRoot);
  const resolvedDist = path.resolve(distDir);
  const fsRoot = path.parse(resolvedOut).root;

  if (resolvedOut === fsRoot) {
    throw new Error(`refusing to use filesystem root as outDir: ${resolvedOut}`);
  }
  if (resolvedOut === resolvedRoot || resolvedRoot.startsWith(`${resolvedOut}${path.sep}`)) {
    throw new Error(`refusing to clean repoRoot or its ancestor as outDir: ${resolvedOut}`);
  }
  if (resolvedOut === resolvedDist || resolvedDist.startsWith(`${resolvedOut}${path.sep}`)) {
    throw new Error(`refusing to clean distDir or its ancestor as outDir: ${resolvedOut}`);
  }
  return resolvedOut;
}

function runExtractTool(cmd, args) {
  const res = spawnSync(cmd, args, { encoding: "utf8" });
  if (res.error) {
    return { ok: false, enoent: res.error.code === "ENOENT", detail: res.error.message };
  }
  if (res.status !== 0) {
    const out = [res.stderr, res.stdout].filter(Boolean).join("\n").trim();
    return { ok: false, enoent: false, detail: `exit ${res.status}${out ? `: ${out}` : ""}` };
  }
  return { ok: true };
}

// defaultExtractArchive 解压 .tar.gz 或 .zip 到独立临时目录，避免不同平台互相覆盖。
function defaultExtractArchive(archivePath, destDir, archiveExt) {
  if (archiveExt === "tar.gz") {
    const res = runExtractTool("tar", ["-xzf", archivePath, "-C", destDir]);
    if (!res.ok) {
      throw new Error(`failed to extract ${archivePath} with tar: ${res.detail}`);
    }
    return;
  }

  if (archiveExt === "zip") {
    const unzipRes = runExtractTool("unzip", ["-oq", archivePath, "-d", destDir]);
    if (unzipRes.ok) {
      return;
    }
    if (unzipRes.enoent) {
      // 无 unzip 时尝试支持 zip 的 bsdtar（macOS / Windows 内置）
      const tarRes = runExtractTool("tar", ["-xf", archivePath, "-C", destDir]);
      if (tarRes.ok) {
        return;
      }
      throw new Error(`failed to extract ${archivePath}: unzip not found and tar fallback failed (${tarRes.detail})`);
    }
    throw new Error(`failed to extract ${archivePath} with unzip: ${unzipRes.detail}`);
  }

  throw new Error(`unsupported archive extension "${archiveExt}" for ${archivePath}`);
}

function buildPlatformPackageJson(templatePkg, platform, version) {
  // 平台子包必须保留与主包一致的 repository 字段，满足 npm publish --provenance 校验。
  return {
    name: platform.pkg,
    version,
    description: `Prebuilt ssh-remote Go binary for ${platform.os}/${platform.cpu}`,
    license: templatePkg.license,
    repository: templatePkg.repository,
    homepage: templatePkg.homepage,
    bugs: templatePkg.bugs,
    os: [platform.os],
    cpu: [platform.cpu],
    preferUnplugged: true,
    files: [platform.binRelPath, "README.md", "LICENSE"],
    publishConfig: {
      access: "public",
    },
  };
}

function buildPlatformReadme(platform) {
  return [
    `# ${platform.pkg}`,
    "",
    `Prebuilt Go binary for \`${MAIN_PACKAGE_NAME}\` on \`${platform.os}/${platform.cpu}\`.`,
    "",
    "This package is installed automatically as an optional dependency of the main CLI package:",
    "",
    "```bash",
    `npm install -g ${MAIN_PACKAGE_NAME}`,
    "```",
    "",
    `See [${MAIN_PACKAGE_NAME}](https://github.com/CodingOX/ssh-remote) for full documentation.`,
    "",
  ].join("\n");
}

function validateMainTemplate(templatePkg, templatePath) {
  if (templatePkg.name !== MAIN_PACKAGE_NAME) {
    throw new Error(`unexpected main package name in ${templatePath}: got "${templatePkg.name}", expected "${MAIN_PACKAGE_NAME}"`);
  }
  const optDeps = templatePkg.optionalDependencies;
  if (!optDeps || typeof optDeps !== "object") {
    throw new Error(`missing optionalDependencies in ${templatePath}`);
  }
  const expectedNames = PLATFORMS.map((p) => p.pkg).sort();
  const actualNames = Object.keys(optDeps).sort();
  if (
    expectedNames.length !== actualNames.length ||
    expectedNames.some((name, idx) => name !== actualNames[idx])
  ) {
    throw new Error(
      `optionalDependencies mismatch in ${templatePath}: expected [${expectedNames.join(", ")}], got [${actualNames.join(", ")}]`
    );
  }
}

function stagePackages(options = {}) {
  const {
    version: rawVersion,
    distDir,
    outDir,
    repoRoot = DEFAULT_REPO_ROOT,
    extractArchive = defaultExtractArchive,
  } = options;

  if (!distDir) {
    throw new Error("distDir is required");
  }
  if (!outDir) {
    throw new Error("outDir is required");
  }

  const { tag, version } = normalizeReleaseVersion(rawVersion);
  const resolvedRoot = path.resolve(repoRoot);
  const resolvedDist = path.resolve(distDir);
  const resolvedOut = assertSafeOutDir(outDir, resolvedRoot, resolvedDist);

  let distStat;
  try {
    distStat = fs.statSync(resolvedDist);
  } catch (err) {
    throw new Error(`dist directory not found: ${resolvedDist} (${err.message})`);
  }
  if (!distStat.isDirectory()) {
    throw new Error(`dist path is not a directory: ${resolvedDist}`);
  }

  // 校验仓库模板与公共元数据文件齐全
  const templateDir = path.join(resolvedRoot, "npm", "ssh-remote");
  const templatePkgPath = path.join(templateDir, "package.json");
  const templateBinPath = path.join(templateDir, "bin", "ssh-remote.js");
  const readmePath = path.join(resolvedRoot, "README.md");
  const licensePath = path.join(resolvedRoot, "LICENSE");

  assertRegularFile(templatePkgPath, "main package template");
  assertRegularFile(templateBinPath, "wrapper bin script");
  assertRegularFile(readmePath, "repository README.md");
  assertRegularFile(licensePath, "repository LICENSE");

  const templatePkg = JSON.parse(fs.readFileSync(templatePkgPath, "utf8"));
  validateMainTemplate(templatePkg, templatePkgPath);

  // 预检全部 6 个归档均存在，缺失任意平台立即失败，杜绝残缺发版
  const missingArchives = [];
  const archiveMap = new Map();
  for (const platform of PLATFORMS) {
    const archiveFile = archiveNameFor(tag, platform);
    const archivePath = path.join(resolvedDist, archiveFile);
    if (!fs.existsSync(archivePath) || !fs.statSync(archivePath).isFile()) {
      missingArchives.push(archiveFile);
    } else {
      archiveMap.set(platform.key, archivePath);
    }
  }
  if (missingArchives.length > 0) {
    throw new Error(`missing release archive(s) in ${resolvedDist}: ${missingArchives.join(", ")}`);
  }

  // 清空并重建输出目录，避免历史残留包混入发布队列
  fs.rmSync(resolvedOut, { recursive: true, force: true });
  fs.mkdirSync(resolvedOut, { recursive: true });

  const tmpExtractRoot = fs.mkdtempSync(path.join(os.tmpdir(), "ssh-remote-npm-stage-"));
  const manifestPackages = [];

  try {
    // 1) 组装 6 个平台子包
    for (const platform of PLATFORMS) {
      const archivePath = archiveMap.get(platform.key);
      const extractDir = path.join(tmpExtractRoot, platform.dirName);
      fs.mkdirSync(extractDir, { recursive: true });
      extractArchive(archivePath, extractDir, platform.archiveExt);

      const extractedBin = path.join(extractDir, archiveBaseDirFor(tag, platform), platform.bin);
      const binStat = assertRegularFile(extractedBin, `extracted binary for ${platform.pkg}`);
      if (binStat.size === 0) {
        throw new Error(`extracted binary is empty: ${extractedBin}`);
      }

      const relDir = path.posix.join("platforms", platform.dirName);
      const pkgDir = path.join(resolvedOut, "platforms", platform.dirName);
      const destBinDir = path.join(pkgDir, "bin");
      const destBinPath = path.join(destBinDir, platform.bin);

      fs.mkdirSync(destBinDir, { recursive: true });
      fs.copyFileSync(extractedBin, destBinPath);
      if (platform.os !== "win32") {
        fs.chmodSync(destBinPath, 0o755);
      }

      const platformPkgJson = buildPlatformPackageJson(templatePkg, platform, version);
      fs.writeFileSync(
        path.join(pkgDir, "package.json"),
        `${JSON.stringify(platformPkgJson, null, 2)}\n`,
        "utf8"
      );
      fs.writeFileSync(path.join(pkgDir, "README.md"), buildPlatformReadme(platform), "utf8");
      fs.copyFileSync(licensePath, path.join(pkgDir, "LICENSE"));

      manifestPackages.push({
        role: "platform",
        name: platform.pkg,
        dir: relDir,
        os: platform.os,
        cpu: platform.cpu,
        bin: platform.binRelPath,
      });
    }

    // 2) 组装主包（置于 manifest 末尾，保证先发子包后发主包）
    const mainDir = path.join(resolvedOut, "main");
    const mainBinDir = path.join(mainDir, "bin");
    const mainBinDest = path.join(mainBinDir, "ssh-remote.js");

    fs.mkdirSync(mainBinDir, { recursive: true });
    fs.copyFileSync(templateBinPath, mainBinDest);
    fs.chmodSync(mainBinDest, 0o755);
    fs.copyFileSync(readmePath, path.join(mainDir, "README.md"));
    fs.copyFileSync(licensePath, path.join(mainDir, "LICENSE"));

    const stagedOptionalDeps = {};
    for (const platform of PLATFORMS) {
      stagedOptionalDeps[platform.pkg] = version;
    }
    const stagedMainPkg = {
      ...templatePkg,
      version,
      optionalDependencies: stagedOptionalDeps,
    };
    fs.writeFileSync(
      path.join(mainDir, "package.json"),
      `${JSON.stringify(stagedMainPkg, null, 2)}\n`,
      "utf8"
    );

    manifestPackages.push({
      role: "main",
      name: MAIN_PACKAGE_NAME,
      dir: "main",
    });

    const manifest = {
      tag,
      version,
      packages: manifestPackages,
    };
    fs.writeFileSync(
      path.join(resolvedOut, "manifest.json"),
      `${JSON.stringify(manifest, null, 2)}\n`,
      "utf8"
    );
    return manifest;
  } finally {
    fs.rmSync(tmpExtractRoot, { recursive: true, force: true });
  }
}

function parseArgs(argv) {
  const opts = {};
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--help" || arg === "-h") {
      opts.help = true;
      continue;
    }
    if (arg === "--version" || arg === "--dist" || arg === "--out" || arg === "--repo-root") {
      const value = argv[i + 1];
      if (!value || value.startsWith("-")) {
        throw new Error(`flag ${arg} requires a value`);
      }
      i += 1;
      if (arg === "--version") opts.version = value;
      if (arg === "--dist") opts.distDir = value;
      if (arg === "--out") opts.outDir = value;
      if (arg === "--repo-root") opts.repoRoot = value;
      continue;
    }
    throw new Error(`unknown argument: ${arg}`);
  }
  return opts;
}

function usageText() {
  return [
    "Usage: node npm/scripts/stage.js --version <vX.Y.Z> --dist <dist-dir> --out <out-dir> [--repo-root <dir>]",
  ].join("\n");
}

function main(argv = process.argv.slice(2)) {
  try {
    const opts = parseArgs(argv);
    if (opts.help) {
      process.stderr.write(`${usageText()}\n`);
      return 0;
    }
    const manifest = stagePackages(opts);
    process.stdout.write(
      `Staged ${manifest.packages.length} npm packages for ${manifest.tag} (${manifest.version}) into ${path.resolve(opts.outDir)}\n`
    );
    return 0;
  } catch (err) {
    process.stderr.write(`stage error: ${err.message}\n`);
    return 1;
  }
}

if (require.main === module) {
  process.exit(main());
}

module.exports = {
  stagePackages,
  parseArgs,
  main,
};
