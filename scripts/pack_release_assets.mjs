#!/usr/bin/env node
/**
 * Build cross-platform GitHub Release archives, WASI binary, SHA256SUMS,
 * Homebrew formula, and Scoop manifest from a single host using CGO_ENABLED=0.
 *
 * Usage:
 *   node scripts/pack_release_assets.mjs VERSION OUTPUT_DIR [--targets linux-amd64,darwin-arm64] [--no-wasi]
 */

import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { copyFileSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const repoRoot = fileURLToPath(new URL('../', import.meta.url));
const repoURL = 'https://github.com/odvcencio/gotreesitter';

const allTargets = [
  { id: 'linux-amd64', goos: 'linux', goarch: 'amd64', ext: '', archive: 'tar.gz', extraEnv: { GOAMD64: 'v1' } },
  { id: 'linux-arm64', goos: 'linux', goarch: 'arm64', ext: '', archive: 'tar.gz', extraEnv: {} },
  { id: 'darwin-arm64', goos: 'darwin', goarch: 'arm64', ext: '', archive: 'tar.gz', extraEnv: {} },
  { id: 'darwin-amd64', goos: 'darwin', goarch: 'amd64', ext: '', archive: 'tar.gz', extraEnv: { GOAMD64: 'v1' } },
  { id: 'windows-amd64', goos: 'windows', goarch: 'amd64', ext: '.exe', archive: 'zip', extraEnv: { GOAMD64: 'v1' } },
  { id: 'windows-arm64', goos: 'windows', goarch: 'arm64', ext: '.exe', archive: 'zip', extraEnv: {} },
];

const commands = [
  { name: 'gotreesitter', pkg: './cmd/gotreesitter' },
  { name: 'grammargen', pkg: './cmd/grammargen' },
  { name: 'tsquery', pkg: './cmd/tsquery' },
];

const host = {
  goos: process.platform === 'win32' ? 'windows' : process.platform,
  goarch: process.arch === 'x64' ? 'amd64' : process.arch,
};

const argv = process.argv.slice(2);
const rawVersion = argv[0];
const destination = argv[1];
let targetFilter = null;
let includeWasi = true;

for (let i = 2; i < argv.length; i++) {
  if (argv[i] === '--targets' && argv[i + 1]) {
    targetFilter = new Set(argv[++i].split(',').map((s) => s.trim()).filter(Boolean));
  } else if (argv[i] === '--no-wasi') {
    includeWasi = false;
  } else {
    throw new Error('Usage: node scripts/pack_release_assets.mjs VERSION OUTPUT_DIR [--targets id1,id2] [--no-wasi]');
  }
}

if (!rawVersion || !destination) {
  throw new Error('Usage: node scripts/pack_release_assets.mjs VERSION OUTPUT_DIR [--targets id1,id2] [--no-wasi]');
}

const version = rawVersion.replace(/^v/, '');
const tag = `v${version}`;
if (!/^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/.test(version)) {
  throw new Error(`Invalid version: ${rawVersion}`);
}

const ldflags = `-ldflags=-s -w -X main.version=${tag}`;

const targets = targetFilter ? allTargets.filter((t) => targetFilter.has(t.id)) : allTargets;
if (targets.length === 0) {
  throw new Error('No matching targets selected');
}

const outDir = resolve(destination);
mkdirSync(outDir, { recursive: true });
for (const name of readdirSync(outDir)) {
  if (/^gotreesitter_.*\.(tar\.gz|zip)$/.test(name) || name === 'SHA256SUMS' || name === 'gotreesitter.rb' || name === 'gotreesitter.json') {
    rmSync(join(outDir, name), { force: true });
  }
}
if (targets.some((t) => t.archive === 'zip')) {
  try {
    execFileSync('python3', ['--version'], { stdio: 'ignore' });
  } catch (cause) {
    throw new Error(`python3 is required to create Windows .zip release archives: ${cause.message}`);
  }
}
const staging = mkdtempSync(join(tmpdir(), 'gotreesitter-release-'));

function copyDir(src, dst) {
  mkdirSync(dst, { recursive: true });
  for (const entry of readdirSync(src, { withFileTypes: true })) {
    const from = join(src, entry.name);
    const to = join(dst, entry.name);
    if (entry.isDirectory()) copyDir(from, to);
    else copyFileSync(from, to);
  }
}

function sha256File(path) {
  return createHash('sha256').update(readFileSync(path)).digest('hex');
}

function createZip(srcDir, zipPath) {
  execFileSync('python3', [
    '-c',
    `import os, sys, zipfile
src, out = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(out, 'w', compression=zipfile.ZIP_DEFLATED) as zf:
    for root, _, files in os.walk(src):
        for f in sorted(files):
            full = os.path.join(root, f)
            zf.write(full, os.path.relpath(full, src))
`,
    srcDir,
    zipPath,
  ], { stdio: 'inherit' });
}

try {
  const checksums = new Map();

  for (const target of targets) {
    const bundleName = `gotreesitter_${version}_${target.goos}_${target.goarch}`;
    const bundleDir = join(staging, bundleName);
    mkdirSync(bundleDir, { recursive: true });

    for (const cmd of commands) {
      const binPath = join(bundleDir, `${cmd.name}${target.ext}`);
      execFileSync('go', [
        'build', '-mod=readonly', '-trimpath', ldflags, '-tags=gotreesitter_no_copyleft',
        '-o', binPath, cmd.pkg,
      ], {
        cwd: repoRoot,
        env: { ...process.env, GOWORK: 'off', CGO_ENABLED: '0', GOOS: target.goos, GOARCH: target.goarch, ...target.extraEnv },
        stdio: 'inherit',
      });
    }

    // Start the program for this machine once, so that no archive ships a
    // program that does not run or names another version.
    if (target.goos === host.goos && target.goarch === host.goarch) {
      const line = execFileSync(join(bundleDir, `gotreesitter${target.ext}`), ['version'], { encoding: 'utf8' });
      if (!line.startsWith(`gotreesitter ${tag} (`)) {
        throw new Error(`The program for ${target.id} names another version than ${tag}: ${line}`);
      }
      process.stdout.write(line);
    }

    copyFileSync(join(repoRoot, 'LICENSE'), join(bundleDir, 'LICENSE'));
    copyFileSync(join(repoRoot, 'THIRD_PARTY_NOTICES'), join(bundleDir, 'THIRD_PARTY_NOTICES'));
    copyDir(join(repoRoot, 'licenses'), join(bundleDir, 'licenses'));

    const archiveName = `${bundleName}.${target.archive}`;
    const archivePath = join(outDir, archiveName);
    if (target.archive === 'tar.gz') {
      execFileSync('tar', ['-czf', archivePath, '-C', staging, bundleName], { stdio: 'inherit' });
    } else {
      createZip(bundleDir, archivePath);
    }
    checksums.set(archiveName, sha256File(archivePath));
  }

  if (includeWasi) {
    const wasiName = `gotreesitter_${version}_wasip1_wasm`;
    const wasiDir = join(staging, wasiName);
    mkdirSync(wasiDir, { recursive: true });
    execFileSync('go', [
      'build', '-mod=readonly', '-trimpath', ldflags, '-tags=gotreesitter_no_copyleft',
      '-o', join(wasiDir, 'gotreesitter.wasm'), './cmd/gotreesitter',
    ], {
      cwd: repoRoot,
      env: { ...process.env, GOWORK: 'off', CGO_ENABLED: '0', GOOS: 'wasip1', GOARCH: 'wasm' },
      stdio: 'inherit',
    });
    copyFileSync(join(repoRoot, 'LICENSE'), join(wasiDir, 'LICENSE'));
    copyFileSync(join(repoRoot, 'THIRD_PARTY_NOTICES'), join(wasiDir, 'THIRD_PARTY_NOTICES'));
    copyDir(join(repoRoot, 'licenses'), join(wasiDir, 'licenses'));
    const wasiArchive = `${wasiName}.tar.gz`;
    const wasiArchivePath = join(outDir, wasiArchive);
    execFileSync('tar', ['-czf', wasiArchivePath, '-C', staging, wasiName], { stdio: 'inherit' });
    checksums.set(wasiArchive, sha256File(wasiArchivePath));
  }

  const sortedNames = Array.from(checksums.keys()).sort();
  writeFileSync(
    join(outDir, 'SHA256SUMS'),
    sortedNames.map((name) => `${checksums.get(name)}  ${name}`).join('\n') + '\n',
  );

  // Emit Homebrew formula when macOS/Linux archives are present.
  const dl = (os, arch, ext = 'tar.gz') => `${repoURL}/releases/download/${tag}/gotreesitter_${version}_${os}_${arch}.${ext}`;
  const sum = (os, arch, ext = 'tar.gz') => checksums.get(`gotreesitter_${version}_${os}_${arch}.${ext}`) || 'PLACEHOLDER';
  if (
    checksums.has(`gotreesitter_${version}_darwin_arm64.tar.gz`) &&
    checksums.has(`gotreesitter_${version}_darwin_amd64.tar.gz`) &&
    checksums.has(`gotreesitter_${version}_linux_arm64.tar.gz`) &&
    checksums.has(`gotreesitter_${version}_linux_amd64.tar.gz`)
  ) {
    const formula = `class Gotreesitter < Formula
  desc "Pure-Go tree-sitter CLI and query tools across 200+ languages"
  homepage "https://gotreesitter.m31labs.dev"
  version "${version}"
  license "MIT"

  on_macos do
    on_arm do
      url "${dl('darwin', 'arm64')}"
      sha256 "${sum('darwin', 'arm64')}"
    end
    on_intel do
      url "${dl('darwin', 'amd64')}"
      sha256 "${sum('darwin', 'amd64')}"
    end
  end

  on_linux do
    on_arm do
      url "${dl('linux', 'arm64')}"
      sha256 "${sum('linux', 'arm64')}"
    end
    on_intel do
      url "${dl('linux', 'amd64')}"
      sha256 "${sum('linux', 'amd64')}"
    end
  end

  def install
    bin.install "gotreesitter", "grammargen", "tsquery"
  end

  test do
    assert_match "gotreesitter ${tag}", shell_output("#{bin}/gotreesitter version")
  end
end
`;
    writeFileSync(join(outDir, 'gotreesitter.rb'), formula);
  }

  // Emit Scoop manifest when Windows archives are present.
  if (
    checksums.has(`gotreesitter_${version}_windows_amd64.zip`) &&
    checksums.has(`gotreesitter_${version}_windows_arm64.zip`)
  ) {
    const scoop = {
      version,
      description: 'Pure-Go tree-sitter CLI and query tools across 200+ languages',
      homepage: 'https://gotreesitter.m31labs.dev',
      license: 'MIT',
      architecture: {
        '64bit': {
          url: dl('windows', 'amd64', 'zip'),
          hash: sum('windows', 'amd64', 'zip'),
        },
        arm64: {
          url: dl('windows', 'arm64', 'zip'),
          hash: sum('windows', 'arm64', 'zip'),
        },
      },
      bin: ['gotreesitter.exe', 'grammargen.exe', 'tsquery.exe'],
    };
    writeFileSync(join(outDir, 'gotreesitter.json'), JSON.stringify(scoop, null, 2) + '\n');
  }
} finally {
  rmSync(staging, { recursive: true, force: true });
}
