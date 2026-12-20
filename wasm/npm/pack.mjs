#!/usr/bin/env node
/**
 * Pack @m31labs/gotreesitter-wasm (prebuilt Go js/wasm runtime + matching wasm_exec.js
 * + ESM/TypeScript wrapper) and optionally @m31labs/gotreesitter-grammars (external .bin blobs).
 *
 * Usage:
 *   node wasm/npm/pack.mjs VERSION OUTPUT_DIR [--with-grammars]
 */

import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const wasmNpmDir = fileURLToPath(new URL('./', import.meta.url));
const repoRoot = fileURLToPath(new URL('../../', import.meta.url));

function loadCopyleftBlobs(root) {
  const manifestPath = join(root, 'licenses', 'grammars.json');
  const parsed = JSON.parse(readFileSync(manifestPath, 'utf8'));
  if (!parsed || !Array.isArray(parsed.entries) || parsed.entries.length === 0) {
    throw new Error(`Invalid or empty grammar license manifest: ${manifestPath}`);
  }
  const set = new Set(
    parsed.entries
      .filter((entry) => entry && entry.copyleft === true)
      .map((entry) => `${entry.name}.bin`),
  );
  if (set.size === 0) {
    throw new Error(`No copyleft grammars found in ${manifestPath}; refusing to pack unvetted blobs`);
  }
  return set;
}

const copyleftBlobs = loadCopyleftBlobs(repoRoot);

const argv = process.argv.slice(2);
const version = argv[0];
const destination = argv[1];
const withGrammars = argv.includes('--with-grammars');

if (!destination || !/^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/.test(version)) {
  throw new Error('Usage: node wasm/npm/pack.mjs VERSION OUTPUT_DIR [--with-grammars]');
}

const outDir = resolve(destination);
mkdirSync(outDir, { recursive: true });
for (const file of readdirSync(outDir)) {
  if (file.endsWith('.tgz') || file === 'SHA256SUMS') {
    rmSync(join(outDir, file), { force: true });
  }
}
const staging = mkdtempSync(join(tmpdir(), 'gotreesitter-wasm-npm-'));

function findWasmExec(goRoot) {
  const candidates = [
    join(goRoot, 'lib', 'wasm', 'wasm_exec.js'),
    join(goRoot, 'misc', 'wasm', 'wasm_exec.js'),
  ];
  for (const p of candidates) {
    if (existsSync(p)) return p;
  }
  throw new Error(`wasm_exec.js not found under GOROOT=${goRoot}`);
}

function copyDir(src, dst) {
  mkdirSync(dst, { recursive: true });
  for (const entry of readdirSync(src, { withFileTypes: true })) {
    const from = join(src, entry.name);
    const to = join(dst, entry.name);
    if (entry.isDirectory()) {
      copyDir(from, to);
    } else {
      copyFileSync(from, to);
    }
  }
}

function pack(dir, manifest) {
  copyFileSync(join(repoRoot, 'LICENSE'), join(dir, 'LICENSE'));
  writeFileSync(join(dir, 'package.json'), JSON.stringify(manifest, null, 2) + '\n');
  execFileSync('npm', ['pack', '--ignore-scripts', '--pack-destination', outDir], {
    cwd: dir,
    stdio: 'inherit',
  });
}

try {
  const goRoot = execFileSync('go', ['env', 'GOROOT'], { encoding: 'utf8' }).trim();
  const wasmExecPath = findWasmExec(goRoot);

  // 1. Pack @m31labs/gotreesitter-wasm
  const runtimeDir = join(staging, 'runtime');
  mkdirSync(runtimeDir);
  execFileSync('go', [
    'build', '-mod=readonly', '-trimpath', '-ldflags=-s -w',
    '-tags=grammar_blobs_external gotreesitter_no_copyleft',
    '-o', join(runtimeDir, 'gotreesitter-runtime.wasm'),
    './wasm/runtime',
  ], {
    cwd: repoRoot,
    env: { ...process.env, GOWORK: 'off', GOOS: 'js', GOARCH: 'wasm' },
    stdio: 'inherit',
  });

  copyFileSync(wasmExecPath, join(runtimeDir, 'wasm_exec.js'));
  copyFileSync(join(wasmNpmDir, 'index.mjs'), join(runtimeDir, 'index.mjs'));
  copyFileSync(join(wasmNpmDir, 'index.d.ts'), join(runtimeDir, 'index.d.ts'));
  copyFileSync(join(wasmNpmDir, 'README.md'), join(runtimeDir, 'README.md'));
  copyFileSync(join(repoRoot, 'THIRD_PARTY_NOTICES'), join(runtimeDir, 'THIRD_PARTY_NOTICES'));
  copyDir(join(repoRoot, 'licenses'), join(runtimeDir, 'licenses'));

  pack(runtimeDir, {
    name: '@m31labs/gotreesitter-wasm',
    version,
    description: 'Prebuilt WebAssembly runtime for gotreesitter (browser, Node, edge)',
    license: 'MIT',
    type: 'module',
    main: './index.mjs',
    types: './index.d.ts',
    exports: {
      '.': {
        types: './index.d.ts',
        import: './index.mjs',
      },
      './gotreesitter-runtime.wasm': './gotreesitter-runtime.wasm',
      './wasm_exec.js': './wasm_exec.js',
    },
    files: [
      'index.mjs',
      'index.d.ts',
      'wasm_exec.js',
      'gotreesitter-runtime.wasm',
      'THIRD_PARTY_NOTICES',
      'licenses',
    ],
    repository: { type: 'git', url: 'git+https://github.com/odvcencio/gotreesitter.git' },
  });

  // 2. Optionally pack @m31labs/gotreesitter-grammars (permissive .bin blobs)
  if (withGrammars) {
    const grammarsDir = join(staging, 'grammars');
    const blobsOut = join(grammarsDir, 'blobs');
    mkdirSync(blobsOut, { recursive: true });
    const srcBlobs = join(repoRoot, 'grammars', 'grammar_blobs');
    const copied = [];
    for (const file of readdirSync(srcBlobs).sort()) {
      if (!file.endsWith('.bin') || copyleftBlobs.has(file)) continue;
      copyFileSync(join(srcBlobs, file), join(blobsOut, file));
      copied.push(file.slice(0, -4));
    }
    writeFileSync(join(grammarsDir, 'manifest.json'), JSON.stringify({ version, grammars: copied }, null, 2) + '\n');
    copyFileSync(join(repoRoot, 'THIRD_PARTY_NOTICES'), join(grammarsDir, 'THIRD_PARTY_NOTICES'));
    copyDir(join(repoRoot, 'licenses'), join(grammarsDir, 'licenses'));
    pack(grammarsDir, {
      name: '@m31labs/gotreesitter-grammars',
      version,
      description: 'Pre-compiled permissive .bin grammar blobs for @m31labs/gotreesitter-wasm',
      license: 'MIT',
      files: ['blobs', 'manifest.json', 'THIRD_PARTY_NOTICES', 'licenses'],
      repository: { type: 'git', url: 'git+https://github.com/odvcencio/gotreesitter.git' },
    });
  }

  const tarballs = readdirSync(outDir).filter((f) => f.endsWith('.tgz')).sort();
  const sums = tarballs.map((file) => {
    const hash = createHash('sha256').update(readFileSync(join(outDir, file))).digest('hex');
    return `${hash}  ${file}`;
  });
  writeFileSync(join(outDir, 'SHA256SUMS'), sums.join('\n') + '\n');
} finally {
  rmSync(staging, { recursive: true, force: true });
}
