#!/usr/bin/env node
"use strict";

// 按 manifest.json 严格顺序发布 npm 包：先发 6 个平台子包，最后发主包 @codingox/ssh-remote。
// 内置幂等检测（跳过已发布的同版本包）、--dry-run、--provenance 与失败即止保护。

const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");
const {
  MAIN_PACKAGE_NAME,
  PLATFORMS,
  normalizeReleaseVersion,
} = require("./platforms");

const NPM_BIN = process.platform === "win32" ? "npm.cmd" : "npm";

function defaultRunCommand(cmd, args, options = {}) {
  return spawnSync(cmd, args, {
    cwd: options.cwd,
    env: options.env || process.env,
    encoding: "utf8",
  });
}

function isNotFoundOutput(stdout, stderr) {
  const trimmedOut = (stdout || "").trim();
  if (trimmedOut) {
    try {
      const parsed = JSON.parse(trimmedOut);
      if (parsed && parsed.error && parsed.error.code === "E404") {
        return true;
      }
    } catch {
      // 非 JSON 输出则继续按文本模式判定
    }
  }
  const combined = `${stdout || ""}\n${stderr || ""}`;
  return (
    /\bE404\b/.test(combined) ||
    /404 Not Found/i.test(combined) ||
    /is not in this registry/i.test(combined) ||
    /No match found for version/i.test(combined)
  );
}

// checkVersionPublished 通过 npm view 判断目标包版本是否已在 registry 存在，支持断点重试幂等。
function checkVersionPublished({ name, version, registry, runCommand = defaultRunCommand }) {
  const args = ["view", `${name}@${version}`, "version", "--json"];
  if (registry) {
    args.push("--registry", registry);
  }
  const res = runCommand(NPM_BIN, args, {});
  if (res.error) {
    throw new Error(`failed to execute "${NPM_BIN} view" for ${name}@${version}: ${res.error.message}`);
  }

  if (res.status === 0) {
    const trimmed = (res.stdout || "").trim();
    if (!trimmed) {
      // npm 某些版本对已存在包但不存在的目标版本返回空 stdout 且 status=0
      return false;
    }
    try {
      const parsed = JSON.parse(trimmed);
      if (typeof parsed === "string") {
        return parsed === version;
      }
      if (Array.isArray(parsed)) {
        return parsed.includes(version);
      }
      return false;
    } catch {
      return trimmed === version;
    }
  }

  if (isNotFoundOutput(res.stdout, res.stderr)) {
    return false;
  }

  const detail = [res.stderr, res.stdout].filter(Boolean).join("\n").trim();
  throw new Error(
    `unable to verify whether ${name}@${version} is already published (exit ${res.status}): ${detail || "unknown error"}`
  );
}

// validateManifestAndPackages 在发起任何网络操作前校验清单完整性、顺序约束和各包版本号。
function validateManifestAndPackages(stageDir) {
  const resolvedStage = path.resolve(stageDir);
  const manifestPath = path.join(resolvedStage, "manifest.json");
  if (!fs.existsSync(manifestPath)) {
    throw new Error(`manifest.json not found in stage directory: ${resolvedStage}`);
  }

  const manifest = JSON.parse(fs.readFileSync(manifestPath, "utf8"));
  const { version } = normalizeReleaseVersion(manifest.version);

  if (!Array.isArray(manifest.packages) || manifest.packages.length !== PLATFORMS.length + 1) {
    throw new Error(
      `manifest.packages must contain ${PLATFORMS.length} platform packages + 1 main package`
    );
  }

  // 严格校验顺序：前 N 项必须全部为 platform，最后 1 项必须为 main
  const platformEntries = manifest.packages.slice(0, PLATFORMS.length);
  const mainEntry = manifest.packages[PLATFORMS.length];

  for (const entry of platformEntries) {
    if (entry.role !== "platform") {
      throw new Error(`publish order violation: platform packages must precede main package (found role="${entry.role}" for ${entry.name})`);
    }
  }
  if (mainEntry.role !== "main" || mainEntry.name !== MAIN_PACKAGE_NAME) {
    throw new Error(`publish order violation: last entry must be main package ${MAIN_PACKAGE_NAME}`);
  }

  const expectedPlatformNames = new Set(PLATFORMS.map((p) => p.pkg));
  const seenNames = new Set();
  const validated = [];

  for (const entry of manifest.packages) {
    if (seenNames.has(entry.name)) {
      throw new Error(`duplicate package in manifest: ${entry.name}`);
    }
    seenNames.add(entry.name);

    if (entry.role === "platform" && !expectedPlatformNames.has(entry.name)) {
      throw new Error(`unexpected platform package in manifest: ${entry.name}`);
    }

    const pkgDir = path.resolve(resolvedStage, entry.dir);
    if (!pkgDir.startsWith(`${resolvedStage}${path.sep}`)) {
      throw new Error(`package dir escapes stageDir: ${entry.dir}`);
    }

    const pkgJsonPath = path.join(pkgDir, "package.json");
    if (!fs.existsSync(pkgJsonPath)) {
      throw new Error(`missing package.json for ${entry.name}: ${pkgJsonPath}`);
    }
    const pkgJson = JSON.parse(fs.readFileSync(pkgJsonPath, "utf8"));
    if (pkgJson.name !== entry.name) {
      throw new Error(`package.json name mismatch in ${pkgDir}: expected ${entry.name}, got ${pkgJson.name}`);
    }
    if (pkgJson.version !== version) {
      throw new Error(`package.json version mismatch in ${pkgDir}: expected ${version}, got ${pkgJson.version}`);
    }
    if (entry.role === "main") {
      for (const p of PLATFORMS) {
        if (!pkgJson.optionalDependencies || pkgJson.optionalDependencies[p.pkg] !== version) {
          throw new Error(
            `main package optionalDependencies[${p.pkg}] must equal ${version}, got ${pkgJson.optionalDependencies && pkgJson.optionalDependencies[p.pkg]}`
          );
        }
      }
    }

    validated.push({ ...entry, pkgDir });
  }

  if (seenNames.size !== PLATFORMS.length + 1) {
    throw new Error(`manifest is missing expected packages`);
  }

  return { version, packages: validated };
}

function publishPackages(options = {}) {
  const {
    stageDir,
    dryRun = false,
    provenance = false,
    registry = "",
    tag = "",
    skipExistsCheck = false,
    runCommand = defaultRunCommand,
    log = (line) => process.stdout.write(`${line}\n`),
  } = options;

  if (!stageDir) {
    throw new Error("stageDir is required");
  }

  const { version, packages } = validateManifestAndPackages(stageDir);
  const results = [];

  for (const entry of packages) {
    if (!skipExistsCheck) {
      const exists = checkVersionPublished({
        name: entry.name,
        version,
        registry,
        runCommand,
      });
      if (exists) {
        log(`[skip] ${entry.name}@${version} already exists on registry`);
        results.push({ name: entry.name, version, role: entry.role, status: "skipped" });
        continue;
      }
    }

    const args = ["publish", "--access", "public"];
    if (provenance) {
      args.push("--provenance");
    }
    if (tag) {
      args.push("--tag", tag);
    }
    if (registry) {
      args.push("--registry", registry);
    }
    if (dryRun) {
      args.push("--dry-run");
    }

    const res = runCommand(NPM_BIN, args, { cwd: entry.pkgDir });
    if (res.error) {
      throw new Error(`failed to execute "${NPM_BIN} publish" for ${entry.name}@${version}: ${res.error.message}`);
    }
    if (res.status !== 0) {
      const detail = [res.stderr, res.stdout].filter(Boolean).join("\n").trim();
      throw new Error(
        `failed to publish ${entry.name}@${version} (exit ${res.status}): ${detail || "unknown error"}`
      );
    }

    const status = dryRun ? "dry-run" : "published";
    log(`[${status}] ${entry.name}@${version}`);
    results.push({ name: entry.name, version, role: entry.role, status });
  }

  return { version, results };
}

function parseArgs(argv) {
  const opts = {
    dryRun: false,
    provenance: false,
    skipExistsCheck: false,
    registry: "",
    tag: "",
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--help" || arg === "-h") {
      opts.help = true;
      continue;
    }
    if (arg === "--dry-run") {
      opts.dryRun = true;
      continue;
    }
    if (arg === "--provenance") {
      opts.provenance = true;
      continue;
    }
    if (arg === "--skip-exists-check") {
      opts.skipExistsCheck = true;
      continue;
    }
    if (arg === "--stage" || arg === "--registry" || arg === "--tag") {
      const value = argv[i + 1];
      if (!value || value.startsWith("-")) {
        throw new Error(`flag ${arg} requires a value`);
      }
      i += 1;
      if (arg === "--stage") opts.stageDir = value;
      if (arg === "--registry") opts.registry = value;
      if (arg === "--tag") opts.tag = value;
      continue;
    }
    throw new Error(`unknown argument: ${arg}`);
  }
  return opts;
}

function usageText() {
  return [
    "Usage: node npm/scripts/publish.js --stage <stage-dir> [--dry-run] [--provenance] [--tag <dist-tag>] [--registry <url>] [--skip-exists-check]",
  ].join("\n");
}

function main(argv = process.argv.slice(2)) {
  try {
    const opts = parseArgs(argv);
    if (opts.help) {
      process.stderr.write(`${usageText()}\n`);
      return 0;
    }
    const { version, results } = publishPackages(opts);
    const published = results.filter((r) => r.status === "published").length;
    const skipped = results.filter((r) => r.status === "skipped").length;
    const dryRuns = results.filter((r) => r.status === "dry-run").length;
    process.stdout.write(
      `Summary for ${version}: published=${published}, skipped=${skipped}, dry-run=${dryRuns}\n`
    );
    return 0;
  } catch (err) {
    process.stderr.write(`publish error: ${err.message}\n`);
    return 1;
  }
}

if (require.main === module) {
  process.exit(main());
}

module.exports = {
  checkVersionPublished,
  validateManifestAndPackages,
  publishPackages,
  parseArgs,
  main,
};
