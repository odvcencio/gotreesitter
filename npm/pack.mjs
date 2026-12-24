import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { copyFileSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const moduleName = 'github.com/odvcencio/gotreesitter';
const name = '@m31labs/gotreesitter';
const allTargets = [
  { id: 'linux-x64', platform: 'linux', arch: 'x64', goos: 'linux', goarch: 'amd64', extraEnv: { GOAMD64: 'v1' } },
  { id: 'linux-arm64', platform: 'linux', arch: 'arm64', goos: 'linux', goarch: 'arm64', extraEnv: {} },
  { id: 'darwin-arm64', platform: 'darwin', arch: 'arm64', goos: 'darwin', goarch: 'arm64', extraEnv: {} },
  { id: 'darwin-x64', platform: 'darwin', arch: 'x64', goos: 'darwin', goarch: 'amd64', extraEnv: { GOAMD64: 'v1' } },
  { id: 'win32-x64', platform: 'win32', arch: 'x64', goos: 'windows', goarch: 'amd64', extraEnv: { GOAMD64: 'v1' } },
  { id: 'win32-arm64', platform: 'win32', arch: 'arm64', goos: 'windows', goarch: 'arm64', extraEnv: {} },
];

const argv = process.argv.slice(2);
const version = argv[0];
const destination = argv[1];
let local = false;
let targetFilter = null;

for (let i = 2; i < argv.length; i++) {
  if (argv[i] === '--local') {
    local = true;
  } else if (argv[i] === '--targets' && argv[i + 1]) {
    targetFilter = new Set(argv[++i].split(',').map((s) => s.trim()).filter(Boolean));
  } else {
    throw new Error('Usage: node npm/pack.mjs VERSION OUTPUT_DIRECTORY [--local] [--targets id1,id2]');
  }
}

if (!destination || !/^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/.test(version)) {
  throw new Error('Usage: node npm/pack.mjs VERSION OUTPUT_DIRECTORY [--local] [--targets id1,id2]');
}

const targets = targetFilter
  ? allTargets.filter((t) => targetFilter.has(t.id))
  : allTargets;
if (targets.length === 0) {
  throw new Error(`No matching targets for --targets`);
}

const output = resolve(destination);
const staging = mkdtempSync(join(tmpdir(), 'gotreesitter-npm-'));
const npmDir = fileURLToPath(new URL('./', import.meta.url));
const common = {
  version,
  license: 'MIT',
  repository: { type: 'git', url: 'git+https://github.com/odvcencio/gotreesitter.git' },
};

function pack(directory, manifest, source) {
  copyFileSync(join(source, 'LICENSE'), join(directory, 'LICENSE'));
  writeFileSync(join(directory, 'package.json'), JSON.stringify(manifest, null, 2) + '\n');
  execFileSync('npm', ['pack', '--ignore-scripts', '--pack-destination', output], {
    cwd: directory,
    stdio: 'inherit',
  });
}

function copyLicenses(source, directory) {
  mkdirSync(directory);
  for (const entry of readdirSync(source, { withFileTypes: true })) {
    const from = join(source, entry.name);
    const to = join(directory, entry.name);
    if (entry.isDirectory()) copyLicenses(from, to);
    else copyFileSync(from, to);
  }
}

function releasedSource() {
  const build = join(staging, 'build');
  mkdirSync(build);
  writeFileSync(join(build, 'go.mod'), [
    'module gotreesitter-npm',
    'go 1.22.0',
    `require ${moduleName} v${version}`,
    '',
  ].join('\n'));
  const download = JSON.parse(execFileSync('go', ['mod', 'download', '-json', `${moduleName}@v${version}`], {
    cwd: build,
    env: { ...process.env, GOWORK: 'off' },
    encoding: 'utf8',
  }));
  return { source: download.Dir, build, target: `${moduleName}/cmd/gotreesitter`, mode: '-mod=mod' };
}

try {
  mkdirSync(output, { recursive: true });
  for (const name of readdirSync(output)) {
    if (name.endsWith('.tgz') || name === 'SHA256SUMS') {
      rmSync(join(output, name), { force: true });
    }
  }
  const checkout = fileURLToPath(new URL('../', import.meta.url));
  const { source, build, target, mode } = local
    ? { source: checkout, build: checkout, target: './cmd/gotreesitter', mode: '-mod=readonly' }
    : releasedSource();
  const optionalDependencies = {};

  for (const { id, platform, arch, goos, goarch, extraEnv } of targets) {
    const packageName = `${name}-${platform}-${arch}`;
    const directory = join(staging, id);
    const binary = platform === 'win32' ? 'gotreesitter.exe' : 'gotreesitter';
    mkdirSync(directory);
    execFileSync('go', [
      'build', mode, '-trimpath', `-ldflags=-s -w -X main.version=v${version}`, '-tags=gotreesitter_no_copyleft',
      '-o', join(directory, binary), target,
    ], {
      cwd: build,
      env: { ...process.env, GOWORK: 'off', CGO_ENABLED: '0', GOOS: goos, GOARCH: goarch, ...extraEnv },
      stdio: 'inherit',
    });
    copyFileSync(join(source, 'THIRD_PARTY_NOTICES'), join(directory, 'THIRD_PARTY_NOTICES'));
    copyLicenses(join(source, 'licenses'), join(directory, 'licenses'));
    pack(directory, {
      ...common,
      name: packageName,
      description: `gotreesitter executable for ${platform} ${arch}`,
      os: [platform],
      cpu: [arch],
      files: [binary, 'THIRD_PARTY_NOTICES', 'licenses'],
    }, source);
    optionalDependencies[packageName] = version;
  }

  const directory = join(staging, 'launcher');
  mkdirSync(directory);
  copyFileSync(join(npmDir, 'gotreesitter.cjs'), join(directory, 'gotreesitter.cjs'));
  copyFileSync(join(npmDir, 'gotreesitter.mjs'), join(directory, 'gotreesitter.mjs'));
  copyFileSync(join(npmDir, 'gotreesitter.d.ts'), join(directory, 'gotreesitter.d.ts'));
  copyFileSync(join(npmDir, 'README.md'), join(directory, 'README.md'));
  copyFileSync(join(npmDir, 'batch-protocol.md'), join(directory, 'batch-protocol.md'));
  copyFileSync(join(source, 'cmd', 'gotreesitter', 'serve-protocol.md'), join(directory, 'serve-protocol.md'));
  pack(directory, {
    ...common,
    name,
    description: 'Parse, query, highlight, tag, outline, and rewrite source code across 200+ languages with gotreesitter',
    main: './gotreesitter.cjs',
    types: './gotreesitter.d.ts',
    exports: {
      '.': {
        types: './gotreesitter.d.ts',
        import: './gotreesitter.mjs',
        require: './gotreesitter.cjs',
      },
    },
    bin: { gotreesitter: './gotreesitter.cjs' },
    files: [
      'gotreesitter.cjs',
      'gotreesitter.mjs',
      'gotreesitter.d.ts',
      'batch-protocol.md',
      'serve-protocol.md',
    ],
    optionalDependencies,
  }, source);

  const tarballs = readdirSync(output).filter((f) => f.endsWith('.tgz')).sort();
  const sums = tarballs.map((file) => {
    const hash = createHash('sha256').update(readFileSync(join(output, file))).digest('hex');
    return `${hash}  ${file}`;
  });
  writeFileSync(join(output, 'SHA256SUMS'), sums.join('\n') + '\n');
} finally {
  rmSync(staging, { recursive: true, force: true });
}
