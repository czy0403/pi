// Build a Linux instance from this checkout. Unlike the cross-platform release CLI,
// the instance ships only the pi-env binary built for the container's architecture.
import { execFileSync } from "node:child_process";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { buildRelease, REPOSITORY, ROAM } from "../../../apps/roam/scripts/build-release.ts";
import { workspaceDependencies } from "../../../apps/roam/scripts/release-local.ts";
import { releaseLock } from "../../../apps/roam/scripts/release-lock.ts";

const output = resolve(process.argv[2]);
const install = join(output, "install");
const packs = join(output, "packs");
await mkdir(output);
await mkdir(install);
await mkdir(packs);

const roam = JSON.parse(await readFile(join(ROAM, "package.json"), "utf8"));
const workspaces = await workspaceDependencies(roam.dependencies);
for (const pkg of workspaces) {
	const script = Object.hasOwn(pkg.scripts, "build:offline") ? "build:offline" : "build";
	execFileSync("npm", ["run", script], { cwd: pkg.directory, stdio: "inherit" });
}
await buildRelease();

// Lock third-party dependencies to the repository's versions and every internal
// package to its own tarball. The install is outside the checkout by design.
const tarballs = new Map();
for (const directory of [ROAM, ...workspaces.map((pkg) => pkg.directory)]) {
	const packed = execFileSync("npm", ["pack", "--ignore-scripts", "--json", "--pack-destination", packs], {
		cwd: directory,
		encoding: "utf8",
		maxBuffer: 16 * 1024 * 1024,
	});
	const [{ name, filename, integrity }] = JSON.parse(packed);
	tarballs.set(name, { spec: `file:${join(packs, filename)}`, integrity });
}
const repositoryLock = JSON.parse(await readFile(join(REPOSITORY, "package-lock.json"), "utf8"));
const lock = releaseLock(repositoryLock, "apps/roam", tarballs);
const manifest = {
	private: true,
	type: "module",
	dependencies: lock.packages[""].dependencies,
	overrides: Object.fromEntries(Array.from(tarballs, ([name, { spec }]) => [name, spec])),
};
await writeFile(join(install, "package.json"), JSON.stringify(manifest));
await writeFile(join(install, "package-lock.json"), JSON.stringify(lock));
execFileSync("npm", ["ci", "--omit=dev", "--ignore-scripts", "--no-audit", "--no-fund"], {
	cwd: install,
	stdio: "inherit",
});
