// Tunnel SSH traffic through the instance's egress HTTP CONNECT proxy.
import http from "node:http";

const [host, port] = process.argv.slice(2);
if (!host || !port || !/^[0-9]{1,5}$/.test(port) || /[\s\x00-\x1f/]/.test(host)) {
	process.stderr.write("vi-ssh-proxy: invalid host or port\n");
	process.exit(2);
}

const target = `${host}:${port}`;
const req = http.request({ host: "127.0.0.1", port: 43129, method: "CONNECT", path: target });

req.on("connect", (res, socket, head) => {
	if (res.statusCode !== 200) {
		process.stderr.write(`vi-ssh-proxy: egress denied (${res.statusCode}) for ${target}\n`);
		socket.destroy();
		process.exit(1);
	}
	if (head.length) process.stdout.write(head);
	process.stdin.pipe(socket);
	socket.pipe(process.stdout);
	socket.on("error", () => process.exit(1));
	socket.on("end", () => process.exit(0));
	process.stdin.on("end", () => socket.end());
});

req.on("response", (res) => {
	process.stderr.write(`vi-ssh-proxy: egress denied (${res.statusCode}) for ${target}\n`);
	res.resume();
	process.exit(1);
});

req.on("error", (err) => {
	process.stderr.write(`vi-ssh-proxy: ${err.message}\n`);
	process.exit(1);
});

req.end();
