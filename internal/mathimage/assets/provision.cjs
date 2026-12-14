'use strict';
// Run explicitly during installation/build, never in the message send path.
// Usage: node scripts/mathimage/provision.cjs [destination]
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const crypto = require('node:crypto');
const { spawnSync } = require('node:child_process');
const cache = process.platform === 'win32' ? process.env.LocalAppData : process.platform === 'darwin' ? path.join(os.homedir(), 'Library', 'Caches') : process.env.XDG_CACHE_HOME || path.join(os.homedir(), '.cache');
const target = path.resolve(process.argv[2] || path.join(cache, 'codex-remote', 'mathimage-v1'));
if (!['win32', 'darwin', 'linux'].includes(process.platform)) throw Error('unsupported math renderer platform');
fs.mkdirSync(path.dirname(target), { recursive: true });
const lock = target + '.provision-lock';
const token = process.env.CODEX_MATHIMAGE_PROVISION_TOKEN || crypto.randomUUID();
if (!/^[a-zA-Z0-9-]+$/.test(token)) throw Error('invalid provision ownership token');
const ownerFile = path.join(lock, 'owner');
if (process.env.CODEX_MATHIMAGE_PROVISION_TOKEN) {
  if (fs.readFileSync(ownerFile, 'utf8') !== token) throw Error('provision lock owner changed');
} else {
  fs.mkdirSync(lock);
  fs.writeFileSync(ownerFile, token);
}
const destination = target + '.staging-' + token;
const backup = target + '.previous-' + token;
try {
fs.mkdirSync(destination);
for (const file of ['package.json', 'package-lock.json', 'render.cjs']) fs.copyFileSync(path.join(__dirname, file), path.join(destination, file));
const npmCLI = [process.env.npm_execpath, path.join(path.dirname(process.execPath), 'node_modules/npm/bin/npm-cli.js'), path.resolve(path.dirname(process.execPath), '../lib/node_modules/npm/bin/npm-cli.js')].filter(Boolean).find(file => fs.existsSync(file));
if (!npmCLI) throw Error('Install Node.js with npm, or provide npm_execpath');
function run(args, env = process.env) {
  const result = spawnSync(process.execPath, args, { cwd: destination, stdio: 'inherit', env, windowsHide: true });
  if (result.error || result.status !== 0) throw result.error || Error(`runtime provisioning failed (${result.status})`);
}
run([npmCLI, 'ci', '--omit=dev', '--no-audit', '--no-fund']);
run([path.join(destination, 'node_modules/playwright/cli.js'), 'install', 'chromium'], { ...process.env, PLAYWRIGHT_BROWSERS_PATH: path.join(destination, 'browsers') });
// Bundle the provisioning host's Node, so sending does not depend on PATH.
fs.copyFileSync(process.execPath, path.join(destination, process.platform === 'win32' ? 'node.exe' : 'node'));
if (process.platform !== 'win32') fs.chmodSync(path.join(destination, 'node'), 0o755);
const fingerprint = crypto.createHash('sha256');
for (const file of ['package-lock.json', 'render.cjs']) fingerprint.update(fs.readFileSync(path.join(__dirname, file)));
fs.writeFileSync(path.join(destination, 'runtime-version'), fingerprint.digest('hex'));
const existed = fs.existsSync(target);
if (existed) fs.renameSync(target, backup);
fs.renameSync(destination, target);
console.log(`Math renderer provisioned: ${target}`);
} finally {
  // Never clean another installation attempt's lock or staging directory.
  if (fs.existsSync(ownerFile) && fs.readFileSync(ownerFile, 'utf8') === token) {
    // Restore the old runtime first if interruption occurred between renames.
    // A failed restoration throws before deleting the backup or staging files.
    if (fs.existsSync(backup)) {
      if (!fs.existsSync(target)) fs.renameSync(backup, target);
      else fs.rmSync(backup, { recursive: true });
    }
    if (fs.existsSync(destination)) fs.rmSync(destination, { recursive: true });
    fs.unlinkSync(ownerFile);
    fs.rmdirSync(lock);
  }
}
