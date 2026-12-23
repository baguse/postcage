#!/usr/bin/env node
import fs from 'node:fs';
import path from 'node:path';
import { execSync } from 'node:child_process';

const root = path.resolve(import.meta.dirname, '..');
const args = process.argv.slice(2);
const shouldCommit = args.includes('--commit');
const shouldTag = args.includes('--tag');
const targetArg = args.find((a) => !a.startsWith('-'));

const versionPath = path.join(root, 'VERSION');
const mcpServerPath = path.join(root, 'internal', 'mcpserver', 'server.go');

const currentVersion = fs.readFileSync(versionPath, 'utf8').trim();

function computeNextVersion(curr, arg) {
	if (!arg) {
		console.error(`Current version: ${curr}`);
		console.error(
			'Usage: node scripts/bump-version.mjs <x.y.z | patch | minor | major> [--commit] [--tag]'
		);
		process.exit(1);
	}
	if (/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(arg)) {
		return arg;
	}
	const match = curr.match(/^(\d+)\.(\d+)\.(\d+)/);
	if (!match) {
		console.error(`Cannot parse current version "${curr}"`);
		process.exit(1);
	}
	let [, maj, min, pat] = match.map(Number);
	if (arg === 'patch') pat += 1;
	else if (arg === 'minor') {
		min += 1;
		pat = 0;
	} else if (arg === 'major') {
		maj += 1;
		min = 0;
		pat = 0;
	} else {
		console.error(`Invalid version argument "${arg}". Expected x.y.z, patch, minor, or major.`);
		process.exit(1);
	}
	return `${maj}.${min}.${pat}`;
}

const nextVersion = computeNextVersion(currentVersion, targetArg);

fs.writeFileSync(versionPath, `${nextVersion}\n`);

if (fs.existsSync(mcpServerPath)) {
	const serverGo = fs.readFileSync(mcpServerPath, 'utf8');
	const updatedServerGo = serverGo.replace(
		/(Name:\s*"postcage",\s*\r?\n\s*Version:\s*")[^"]+(")/,
		`$1${nextVersion}$2`
	);
	fs.writeFileSync(mcpServerPath, updatedServerGo);
}

console.log(`Version updated: ${currentVersion} -> ${nextVersion}`);
console.log('Updated: VERSION, internal/mcpserver/server.go');

if (shouldCommit) {
	execSync(
		`git add VERSION internal/mcpserver/server.go && git commit -m "chore(release): bump version to ${nextVersion}"`,
		{ cwd: root, stdio: 'inherit' }
	);
}

if (shouldTag) {
	execSync(`git tag -a "v${nextVersion}" -m "Release v${nextVersion}"`, {
		cwd: root,
		stdio: 'inherit'
	});
	console.log(`Created git tag: v${nextVersion}`);
}
