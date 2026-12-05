import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { createReadStream, readdirSync, statSync } from 'node:fs';
import { createServer } from 'node:http';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const [directory, npmCLI, smoke, ...packages] = process.argv.slice(2);
if (!directory || !npmCLI || !smoke || packages.length === 0) {
  throw new Error('Usage: node smoke-packed.mjs TAR_DIRECTORY NPM_CLI_JS CHECK_MJS PACKAGE [PACKAGE ...]');
}

const tarballs = new Map();
const manifests = new Map();
for (const file of readdirSync(directory).filter((name) => name.endsWith('.tgz'))) {
  const path = join(resolve(directory), file);
  const manifest = JSON.parse(execFileSync('tar', ['-xOzf', path, 'package/package.json']));
  const { name, version } = manifest;
  if (!name || !version || manifests.has(name)) {
    throw new Error(`Expected one tarball per package with a name and version: ${file}`);
  }
  const hash = createHash('sha512');
  for await (const chunk of createReadStream(path)) {
    hash.update(chunk);
  }
  const integrity = `sha512-${hash.digest('base64')}`;
  tarballs.set(`/-/tarballs/${file}`, { path, size: statSync(path).size });
  manifests.set(`/${name}`, { manifest, integrity, file });
}
if (tarballs.size === 0) {
  throw new Error(`No npm tarballs found in ${directory}`);
}

const host = '127.0.0.1';
const server = createServer((request, response) => {
  let path;
  try {
    path = decodeURIComponent(request.url);
  } catch {
    response.writeHead(400).end();
    return;
  }
  const archive = tarballs.get(path);
  if (archive) {
    response.writeHead(200, { 'content-type': 'application/octet-stream', 'content-length': archive.size });
    const stream = createReadStream(archive.path);
    stream.on('error', (error) => response.destroy(error));
    stream.pipe(response);
    return;
  }
  const entry = manifests.get(path);
  if (!entry) {
    response.writeHead(404).end();
    return;
  }
  const { manifest, integrity, file } = entry;
  const tarball = `${registry}/-/tarballs/${encodeURIComponent(file)}`;
  response.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({
    name: manifest.name,
    'dist-tags': { latest: manifest.version },
    versions: { [manifest.version]: { ...manifest, dist: { integrity, tarball } } },
  }));
});

server.listen(0, host);
await once(server, 'listening');
const registry = `http://${host}:${server.address().port}`;
const runner = fileURLToPath(new URL('./smoke-install.mjs', import.meta.url));
try {
  const env = { ...process.env };
  for (const name of Object.keys(env)) {
    if (name.toLowerCase() === 'npm_config_registry') delete env[name];
  }
  env.npm_config_registry = registry;
  const child = spawn(process.execPath, [runner, npmCLI, smoke, ...packages], { stdio: 'inherit', env });
  const [code] = await once(child, 'exit');
  process.exitCode = code ?? 1;
} finally {
  server.close();
}
