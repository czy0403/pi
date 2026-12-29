// The instance has only loopback. The Gateway mounts its socket directory read-only.
import { spawn, execFile } from "node:child_process";
import { unlinkSync, mkdirSync, lstatSync, symlinkSync, readlinkSync, writeFileSync, statSync } from "node:fs";
import { createServer as httpServer } from "node:http";
import { connect, createServer } from "node:net";
import { relay } from "./network.mjs";
import { refresh, update } from "./models.mjs";

// Fail closed if persistent home storage is missing or not writable.
function verifyHomeStorage() {
	const home = process.env.HOME || "/home/node";
	const st = statSync(home);
	if (!st.isDirectory()) throw Error("persistent home is not a directory");
	const probe = `${home}/.vi-roam-storage-probe-${process.pid}`;
	writeFileSync(probe, "ok", { mode: 0o600 });
	unlinkSync(probe);
}
verifyHomeStorage();

relay("out", 43129);
relay("scheduler", 43130);
refresh();

async function settings(request, response, managed) {
	try {
		let body = "";
		request.setEncoding("utf8");
		for await (const chunk of request) {
			body += chunk;
			if (body.length > 16384) throw Error("size");
		}
		const input = JSON.parse(body);
		if (!managed && (input.managed || input.expires || input.previous)) throw Error("source");
		if (input.action?.startsWith("mode:")) input.action = "mode";
		response.end(JSON.stringify(await update(input)));
	} catch (e) {
		const reasons = {
			denied: "授权失败，请检查个人 Key",
			offline: "服务不可用，请检查地址和联网策略",
			unbind: "请先撤销或移除原有绑定",
			address: "需要 HTTPS 服务地址",
			conflict: "检测到已有个人 models.json，已保留原文件，未接管。",
		};
		response.writeHead(400);
		response.end(JSON.stringify({ failure: reasons[e.message] ?? "操作未完成，请检查配置和权限" }));
	}
}
const settingsPath = "/tmp/vi-roam-settings.sock";
try {
	unlinkSync(settingsPath);
} catch (e) {
	if (e.code !== "ENOENT") throw e;
}
httpServer((req, res) => settings(req, res, false)).listen(settingsPath);

const args = ["--conditions=source", "--disable-warning=ExperimentalWarning", "/opt/pi/apps/roam/src/bin.ts"];
const plugins = "/home/node/.config/pi/server/default/plugins";
mkdirSync(plugins, { recursive: true });
const managedPlugins = ["scheduler", "environment"];
// Auto-enable vos-frame for new multi-user instances without conflicting with legacy install-frame.sh.
const legacyFrameDir = "/home/node/.local/vi-roam/frame-0.1.0-checked";
if (process.env.PLATFORM_HOST && !lstatSync(legacyFrameDir, { throwIfNoEntry: false })) {
	managedPlugins.push("vos-frame");
}
for (const name of managedPlugins) {
	const source = "/opt/pi/ictrek.app/plugins/" + name;
	const dest = plugins + "/ictrek-" + name;
	if (!lstatSync(dest, { throwIfNoEntry: false })) symlinkSync(source, dest);
	else if (readlinkSync(dest) !== source) throw Error("Existing plugin path is not managed by Vi Roam");
}
const host = process.env.ROAM_HOST;
const server = spawn(process.execPath, [...args, "server", "--port", "43127", "--public-host", host], {
	stdio: "ignore", // The initial owner URL must never enter container logs.
});
server.on("exit", (code) => process.exit(code ?? 1));
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => server.kill(signal));

function socket(name) {
	mkdirSync("/bridge/run", { recursive: true, mode: 0o700 });
	const path = "/bridge/run/" + name;
	try {
		unlinkSync(path);
	} catch (error) {
		if (error.code !== "ENOENT") throw error;
	}
	return path;
}
createServer((client) => {
	const upstream = connect(43127, "127.0.0.1");
	client.on("error", () => upstream.destroy());
	upstream.on("error", () => client.destroy());
	client.on("close", () => upstream.destroy());
	upstream.on("close", () => client.destroy());
	client.pipe(upstream).pipe(client);
}).listen(socket("web"));

httpServer((request, response) => {
	if (request.method === "POST" && request.url === "/scheduler") return settings(request, response, true);
	if (request.method !== "POST" || request.url !== "/login") return response.writeHead(404).end();
	refresh();
	execFile(process.execPath, [...args, "login", "--link"], { timeout: 15000 }, (error, stdout) => {
		const link = stdout.match(/^Open (http:\/\/(?:127\.0\.0\.1|localhost):43127\/\S*)/m)?.[1];
		if (error || !link) return response.writeHead(503).end();
		const url = new URL(link);
		response.end(url.pathname + url.search + url.hash);
	});
}).listen(socket("control"));
