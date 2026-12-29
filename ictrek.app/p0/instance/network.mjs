// All outbound traffic crosses a Unix socket to a separate policy process.
import { createServer, connect } from "node:net";
import http from "node:http";

export function relay(name, port) {
	const server = createServer((client) => {
		const peer = connect("/bridge/run/" + name);
		client.on("error", () => peer.destroy());
		client.on("close", () => peer.destroy());
		peer.on("error", () => client.destroy());
		peer.on("close", () => client.destroy());
		peer.pipe(client).pipe(peer);
	});
	server.listen(port, "127.0.0.1");
}

export function policy(mode) {
	return new Promise((resolve, reject) => {
		const req = http.request(
			{ socketPath: "/bridge/run/mode", method: mode ? "POST" : "GET", path: "/" + (mode || ""), timeout: 3000 },
			(res) => {
				let body = "";
				res.on("data", (chunk) => (body += chunk));
				res.on("end", () => (res.statusCode === 200 ? resolve(body) : reject(Error("network policy"))));
			},
		);
		req.on("timeout", () => req.destroy(Error("timeout")));
		req.on("error", reject);
		req.end();
	});
}
