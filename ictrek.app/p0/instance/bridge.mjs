// The instance has only loopback. The Gateway mounts its socket directory read-only.
import { spawn, execFile } from "node:child_process";
import { unlinkSync } from "node:fs";
import { createServer as httpServer } from "node:http";
import { connect, createServer } from "node:net";

const args = ["--conditions=source", "--disable-warning=ExperimentalWarning", "/opt/pi/apps/roam/src/bin.ts"];
const host = process.env.ROAM_HOST;
const server = spawn(process.execPath, [...args, "server", "--port", "43127", "--public-host", host], {
	stdio: "ignore", // The initial owner URL must never enter container logs.
});
server.on("exit", (code) => process.exit(code ?? 1));
for (const signal of ["SIGINT", "SIGTERM"]) process.on(signal, () => server.kill(signal));

function socket(name) {
	const path = "/bridge/run/" + name;
	try { unlinkSync(path); } catch (error) { if (error.code !== "ENOENT") throw error; }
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
	if (request.method !== "POST" || request.url !== "/login") return response.writeHead(404).end();
	execFile(process.execPath, [...args, "login", "--link"], {timeout: 15000}, (error, stdout) => {
		const link = stdout.match(/^Open (http:\/\/(?:127\.0\.0\.1|localhost):43127\/\S*)/m)?.[1];
		if (error || !link) return response.writeHead(503).end();
		const url = new URL(link);
		response.end(url.pathname + url.search + url.hash);
	});
}).listen(socket("control"));
