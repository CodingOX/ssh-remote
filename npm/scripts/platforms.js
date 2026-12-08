"use strict";

// 6 平台 Go 构建归档与 npm optionalDependencies 子包的统一映射定义。
// 所有 Go 产物均为 CGO_ENABLED=0 静态二进制，因此平台子包故意不设置 libc 限制，
// 以同时兼容 glibc 与 musl（Alpine 等）发行版。

const SCOPE = "@codingox";
const MAIN_PACKAGE_NAME = `${SCOPE}/ssh-remote`;
const SEMVER_RELEASE_RE = /^v?([0-9]+\.[0-9]+\.[0-9]+)$/;

const PLATFORMS = Object.freeze([
  Object.freeze({
    key: "darwin:arm64",
    goos: "darwin",
    goarch: "arm64",
    os: "darwin",
    cpu: "arm64",
    pkg: `${SCOPE}/ssh-remote-darwin-arm64`,
    dirName: "ssh-remote-darwin-arm64",
    bin: "ssh-remote",
    binRelPath: "bin/ssh-remote",
    archiveExt: "tar.gz",
  }),
  Object.freeze({
    key: "darwin:x64",
    goos: "darwin",
    goarch: "amd64",
    os: "darwin",
    cpu: "x64",
    pkg: `${SCOPE}/ssh-remote-darwin-x64`,
    dirName: "ssh-remote-darwin-x64",
    bin: "ssh-remote",
    binRelPath: "bin/ssh-remote",
    archiveExt: "tar.gz",
  }),
  Object.freeze({
    key: "linux:arm64",
    goos: "linux",
    goarch: "arm64",
    os: "linux",
    cpu: "arm64",
    pkg: `${SCOPE}/ssh-remote-linux-arm64`,
    dirName: "ssh-remote-linux-arm64",
    bin: "ssh-remote",
    binRelPath: "bin/ssh-remote",
    archiveExt: "tar.gz",
  }),
  Object.freeze({
    key: "linux:x64",
    goos: "linux",
    goarch: "amd64",
    os: "linux",
    cpu: "x64",
    pkg: `${SCOPE}/ssh-remote-linux-x64`,
    dirName: "ssh-remote-linux-x64",
    bin: "ssh-remote",
    binRelPath: "bin/ssh-remote",
    archiveExt: "tar.gz",
  }),
  Object.freeze({
    key: "win32:arm64",
    goos: "windows",
    goarch: "arm64",
    os: "win32",
    cpu: "arm64",
    pkg: `${SCOPE}/ssh-remote-win32-arm64`,
    dirName: "ssh-remote-win32-arm64",
    bin: "ssh-remote.exe",
    binRelPath: "bin/ssh-remote.exe",
    archiveExt: "zip",
  }),
  Object.freeze({
    key: "win32:x64",
    goos: "windows",
    goarch: "amd64",
    os: "win32",
    cpu: "x64",
    pkg: `${SCOPE}/ssh-remote-win32-x64`,
    dirName: "ssh-remote-win32-x64",
    bin: "ssh-remote.exe",
    binRelPath: "bin/ssh-remote.exe",
    archiveExt: "zip",
  }),
]);

// normalizeReleaseVersion 校验并拆分正式版本号（对齐 release.yml 的 vMAJOR.MINOR.PATCH 规则）。
function normalizeReleaseVersion(raw) {
  if (typeof raw !== "string") {
    throw new Error(`invalid release version: ${String(raw)} (expected vMAJOR.MINOR.PATCH or MAJOR.MINOR.PATCH)`);
  }
  const trimmed = raw.trim();
  const match = SEMVER_RELEASE_RE.exec(trimmed);
  if (!match) {
    throw new Error(`invalid release version "${raw}": must match vMAJOR.MINOR.PATCH or MAJOR.MINOR.PATCH`);
  }
  const version = match[1];
  return {
    tag: `v${version}`,
    version,
  };
}

function archiveBaseDirFor(tag, platform) {
  return `ssh-remote_${tag}_${platform.goos}_${platform.goarch}`;
}

function archiveNameFor(tag, platform) {
  return `${archiveBaseDirFor(tag, platform)}.${platform.archiveExt}`;
}

module.exports = {
  SCOPE,
  MAIN_PACKAGE_NAME,
  PLATFORMS,
  normalizeReleaseVersion,
  archiveBaseDirFor,
  archiveNameFor,
};
