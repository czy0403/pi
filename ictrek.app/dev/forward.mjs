// Chord checks both the socket address and Host. Preserve HTTP and WebSocket bytes.
import { connect, createServer } from "node:net";

createServer((client) => {
	const upstream = connect(43127, "127.0.0.1");
	client.on("error", () => upstream.destroy());
	upstream.on("error", () => client.destroy());
	client.on("close", () => upstream.destroy());
	upstream.on("close", () => client.destroy());
	client.pipe(upstream).pipe(client);
}).listen(43128, "0.0.0.0", () => console.log("Local TCP forwarder listening on container port 43128"));
