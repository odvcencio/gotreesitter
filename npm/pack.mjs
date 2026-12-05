import { execFileSync } from 'node:child_process';
import { copyFileSync, mkdirSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const moduleName = 'github.com/odvcencio/gotreesitter';
const name = '@m31labs/gotreesitter';
const targets = [
  { platform: 'linux', goos: 'linux' },
  { platform: 'win32', goos: 'windows' },
];
const [version, destination, option, ...extra] = process.argv.slice(2);
if (!destination || !/^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/.test(version) ||
    (option !== undefined && option !== '--local') || extra.length !== 0) {
  throw new Error('Usage: node npm/pack.mjs VERSION OUTPUT_DIRECTORY [--local]');
}

const local = option === '--local';
const output = resolve(destination);
const staging = mkdtempSync(join(tmpdir(), 'gotreesitter-npm-'));
const launcher = fileURLToPath(new URL('./gotreesitter.cjs', import.meta.url));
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
  const checkout = fileURLToPath(new URL('../', import.meta.url));
  const { source, build, target, mode } = local
    ? { source: checkout, build: checkout, target: './cmd/gotreesitter', mode: '-mod=readonly' }
    : releasedSource();
  const optionalDependencies = {};

  for (const { platform, goos } of targets) {
    const packageName = `${name}-${platform}-x64`;
    const directory = join(staging, platform);
    const binary = platform === 'win32' ? 'gotreesitter.exe' : 'gotreesitter';
    mkdirSync(directory);
    execFileSync('go', [
      'build', mode, '-trimpath', '-ldflags=-s -w', '-tags=gotreesitter_no_copyleft',
      '-o', join(directory, binary), target,
    ], {
      cwd: build,
      env: { ...process.env, GOWORK: 'off', CGO_ENABLED: '0', GOOS: goos, GOARCH: 'amd64', GOAMD64: 'v1' },
      stdio: 'inherit',
    });
    copyFileSync(join(source, 'THIRD_PARTY_NOTICES'), join(directory, 'THIRD_PARTY_NOTICES'));
    copyLicenses(join(source, 'licenses'), join(directory, 'licenses'));
    pack(directory, {
      ...common,
      name: packageName,
      description: `gotreesitter executable for ${platform} x64`,
      os: [platform],
      cpu: ['x64'],
      files: [binary, 'THIRD_PARTY_NOTICES', 'licenses'],
    }, source);
    optionalDependencies[packageName] = version;
  }

  const directory = join(staging, 'launcher');
  mkdirSync(directory);
  copyFileSync(launcher, join(directory, 'gotreesitter.cjs'));
  copyFileSync(fileURLToPath(new URL('./README.md', import.meta.url)), join(directory, 'README.md'));
  copyFileSync(fileURLToPath(new URL('./batch-protocol.md', import.meta.url)), join(directory, 'batch-protocol.md'));
  pack(directory, {
    ...common,
    name,
    description: 'Parse and query source code with gotreesitter',
    main: './gotreesitter.cjs',
    bin: { gotreesitter: './gotreesitter.cjs' },
    files: ['gotreesitter.cjs', 'batch-protocol.md'],
    optionalDependencies,
  }, source);
} finally {
  rmSync(staging, { recursive: true, force: true });
}
