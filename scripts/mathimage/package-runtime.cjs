'use strict';
// Produce a native runtime sidecar. Provision on each supported target host;
// Chromium is architecture-specific and cannot be cross-compiled by Go.
const { spawnSync } = require('node:child_process');
const path = require('node:path');
const fs = require('node:fs');
const output = path.resolve(process.argv[2] || 'dist');
const platform = { win32: 'windows', darwin: 'darwin', linux: 'linux' }[process.platform];
const arch = { x64: 'amd64', arm64: 'arm64' }[process.arch];
if (!platform || !arch || (platform === 'windows' && arch !== 'amd64')) throw Error('unsupported target');
fs.mkdirSync(output, { recursive: true });
const staging = fs.mkdtempSync(path.join(output, '.mathimage-'));
const runtime = path.join(staging, 'mathimage');
const provision = spawnSync(process.execPath, [path.join(__dirname, 'provision.cjs'), runtime], { stdio: 'inherit', windowsHide: true });
if (provision.status !== 0) process.exit(provision.status || 1);
const archive = path.join(output, `codex-remote-mathimage-v1_${platform}_${arch}.tar.gz`);
const result = spawnSync('tar', ['-czf', archive, '-C', staging, 'mathimage'], { stdio: 'inherit', windowsHide: true });
if (result.status !== 0) process.exit(result.status || 1);
// The only recursively removed path is the mkdtemp-created child of output.
fs.rmSync(staging, { recursive: true });
console.log(archive);
