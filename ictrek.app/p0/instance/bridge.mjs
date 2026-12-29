// The instance has only loopback. The Gateway mounts its socket directory read-only.
import { spawn, execFile } from "node:child_process";
import {
	unlinkSync,
	mkdirSync,
	lstatSync,
	symlinkSync,
	readlinkSync,
	writeFileSync,
	statSync,
	readFileSync,
	readdirSync,
} from "node:fs";
import { createServer as httpServer, request as httpRequest } from "node:http";
import { connect, createServer } from "node:net";
import { relay } from "./network.mjs";
import { refresh, update } from "./models.mjs";

const startedAt = Date.now();
const logRing = [];
const MAX_LOGS = 200;

function redactLog(msg) {
	return String(msg ?? "")
		.replace(/Bearer\s+[A-Za-z0-9._~+/=-]+/gi, "Bearer [REDACTED]")
		.replace(/\b(token|api_key|secret|password|cookie|ticket|code|key)\b\s*[:=]\s*[^\s,;"]+/gi, "$1=[REDACTED]")
		.slice(0, 300);
}

function addInstanceLog(level, message) {
	logRing.push({
		ts: new Date().toISOString(),
		level,
		component: "instance",
		message: redactLog(message),
	});
	if (logRing.length > MAX_LOGS) logRing.shift();
}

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

// Expose only explicitly mounted external directory slots under ~/external/<name>.
function syncExternalSymlinks() {
	const home = process.env.HOME || "/home/node";
	const extRoot = `${home}/external`;
	const slots = [
		{ env: "EXT_RO_1_NAME", target: "/ext/ro-1" },
		{ env: "EXT_RO_2_NAME", target: "/ext/ro-2" },
		{ env: "EXT_RW_1_NAME", target: "/ext/rw-1" },
		{ env: "EXT_RW_2_NAME", target: "/ext/rw-2" },
	];
	const active = new Map();
	for (const s of slots) {
		const raw = (process.env[s.env] || "").trim();
		if (raw && /^[A-Za-z0-9._-]{1,64}$/.test(raw)) {
			active.set(raw, s.target);
		}
	}
	if (active.size === 0 && !lstatSync(extRoot, { throwIfNoEntry: false })) {
		return;
	}
	mkdirSync(extRoot, { recursive: true, mode: 0o755 });
	for (const entry of readdirSync(extRoot)) {
		const full = `${extRoot}/${entry}`;
		try {
			const st = lstatSync(full);
			if (st.isSymbolicLink() && !active.has(entry)) {
				unlinkSync(full);
			}
		} catch {}
	}
	for (const [name, target] of active) {
		const linkPath = `${extRoot}/${name}`;
		try {
			const st = lstatSync(linkPath, { throwIfNoEntry: false });
			if (st && st.isSymbolicLink() && readlinkSync(linkPath) === target) continue;
			if (st && st.isSymbolicLink()) unlinkSync(linkPath);
			if (!lstatSync(linkPath, { throwIfNoEntry: false })) {
				symlinkSync(target, linkPath);
			}
		} catch (err) {
			addInstanceLog("warn", `external mount link failed for ${name}: ${err.code || err.message}`);
		}
	}
	addInstanceLog("info", `external directory links synced (count=${active.size})`);
}
syncExternalSymlinks();

function readCgroupNumber(path) {
	try {
		const raw = readFileSync(path, "utf8").trim();
		if (!raw || raw === "max") return 0;
		const n = Number(raw);
		return Number.isFinite(n) ? n : 0;
	} catch {
		return 0;
	}
}

function readCpuUsageSec() {
	try {
		const raw = readFileSync("/sys/fs/cgroup/cpu.stat", "utf8");
		const m = raw.match(/^usage_usec\s+(\d+)/m);
		return m ? Number(m[1]) / 1e6 : 0;
	} catch {
		return 0;
	}
}

function countChildWorkerProcesses() {
	try {
		let count = 0;
		for (const entry of readdirSync("/proc")) {
			if (!/^\d+$/.test(entry)) continue;
			const pid = Number(entry);
			if (pid <= 1 || pid === process.pid) continue;
			try {
				const cmd = readFileSync(`/proc/${entry}/cmdline`, "utf8").replace(/\0/g, " ");
				if (cmd.includes("worker") || cmd.includes("coding-agent")) count++;
			} catch {}
		}
		return count;
	} catch {
		return 0;
	}
}

function collectMetrics() {
	const memBytes = readCgroupNumber("/sys/fs/cgroup/memory.current");
	const memMaxBytes = readCgroupNumber("/sys/fs/cgroup/memory.max");
	const pidsCur = readCgroupNumber("/sys/fs/cgroup/pids.current");
	const pidsMax = readCgroupNumber("/sys/fs/cgroup/pids.max");
	const activeTasks = countChildWorkerProcesses();
	return {
		version: process.env.VI_ROAM_VERSION || "",
		mem_used_mb: Math.round((memBytes / (1024 * 1024)) * 10) / 10,
		mem_limit_mb: Math.round((memMaxBytes / (1024 * 1024)) * 10) / 10,
		cpu_usage_sec: Math.round(readCpuUsageSec() * 100) / 100,
		pids_current: pidsCur,
		pids_max: pidsMax,
		active_tasks: activeTasks,
		busy: activeTasks > 0,
		uptime_sec: Math.floor((Date.now() - startedAt) / 1000),
	};
}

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
addInstanceLog("info", `pi-roam server spawned (version=${process.env.VI_ROAM_VERSION || "dev"})`);
server.on("exit", (code) => {
	addInstanceLog("warn", `pi-roam server exited with code ${code ?? 1}`);
	process.exit(code ?? 1);
});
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

// Isolated local dev-server preview proxy (never forwards to reserved internal ports).
const RESERVED_PREVIEW_PORTS = new Set([43127, 43128, 43129, 43130]);
function parsePreviewPort(raw) {
	const p = Number.parseInt(String(raw ?? ""), 10);
	if (!Number.isInteger(p) || p < 1024 || p > 65535 || RESERVED_PREVIEW_PORTS.has(p)) return 0;
	return p;
}

const previewSrv = httpServer((req, res) => {
	const port = parsePreviewPort(req.headers["x-vi-roam-preview-port"]);
	if (!port) {
		res.writeHead(403).end("preview port denied");
		return;
	}
	const headers = { ...req.headers, host: `127.0.0.1:${port}` };
	delete headers["x-vi-roam-preview-port"];
	delete headers["cookie"];
	delete headers["authorization"];
	const upstream = httpRequest(
		{ hostname: "127.0.0.1", port, path: req.url, method: req.method, headers },
		(upRes) => {
			const outHeaders = { ...upRes.headers };
			delete outHeaders["set-cookie"];
			res.writeHead(upRes.statusCode || 502, outHeaders);
			upRes.pipe(res);
		},
	);
	upstream.on("error", () => {
		if (!res.headersSent) res.writeHead(502).end("preview target unreachable");
	});
	req.pipe(upstream);
});

previewSrv.on("upgrade", (req, clientSock, head) => {
	const port = parsePreviewPort(req.headers["x-vi-roam-preview-port"]);
	if (!port) {
		clientSock.end("HTTP/1.1 403 Forbidden\r\n\r\n");
		return;
	}
	const upstream = connect(port, "127.0.0.1", () => {
		const lines = [`${req.method} ${req.url} HTTP/1.1`];
		for (const [k, v] of Object.entries(req.headers)) {
			const lk = k.toLowerCase();
			if (lk === "x-vi-roam-preview-port" || lk === "cookie" || lk === "authorization") continue;
			lines.push(`${k}: ${lk === "host" ? `127.0.0.1:${port}` : v}`);
		}
		upstream.write(lines.join("\r\n") + "\r\n\r\n");
		if (head?.length) upstream.write(head);
		clientSock.pipe(upstream).pipe(clientSock);
	});
	upstream.on("error", () => clientSock.destroy());
	clientSock.on("error", () => upstream.destroy());
});
previewSrv.listen(socket("preview"));

function stopWorkerProcesses() {
	let stopped = 0;
	try {
		for (const entry of readdirSync("/proc")) {
			if (!/^\d+$/.test(entry)) continue;
			const pid = Number(entry);
			if (pid <= 1 || pid === process.pid || pid === server.pid) continue;
			try {
				const cmd = readFileSync(`/proc/${entry}/cmdline`, "utf8").replace(/\0/g, " ");
				if (cmd.includes("worker") || cmd.includes("coding-agent")) {
					process.kill(pid, "SIGTERM");
					stopped++;
				}
			} catch {}
		}
	} catch {}
	addInstanceLog("info", `owner stopped active worker tasks (count=${stopped})`);
	return stopped;
}

httpServer((request, response) => {
	if (request.method === "GET" && request.url === "/metrics") {
		response.setHeader("Content-Type", "application/json");
		return response.end(JSON.stringify(collectMetrics()));
	}
	if (request.method === "GET" && request.url === "/logs") {
		response.setHeader("Content-Type", "application/json");
		return response.end(JSON.stringify({ entries: [...logRing].reverse() }));
	}
	if (request.method === "POST" && request.url === "/collab/revoke") {
		const m = collectMetrics();
		addInstanceLog("info", `collaboration revoked (running_tasks=${m.active_tasks})`);
		response.setHeader("Content-Type", "application/json");
		return response.end(JSON.stringify({ cancelled_queued: 0, running_tasks: m.active_tasks, busy: m.busy }));
	}
	if (request.method === "POST" && request.url === "/tasks/stop") {
		const stopped = stopWorkerProcesses();
		response.setHeader("Content-Type", "application/json");
		return response.end(JSON.stringify({ stopped }));
	}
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
