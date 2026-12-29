// Resolve the personal credential just before a worker request.
import { readFileSync } from "node:fs";
import { homedir } from "node:os";
import { pathToFileURL } from "node:url";

export const root = homedir() + "/.local/share/vi-roam";
export const local = "http://127.0.0.1:43130";
export async function get(binding, suffix, init = {}) {
	const response = await fetch(binding.origin + suffix, {
		...init,
		redirect: "error",
		signal: AbortSignal.timeout(init.method === "POST" ? 75000 : 10000),
		headers: { Authorization: "Bearer " + binding.key, "Content-Type": "application/json" },
	});
	if (!response.ok) throw Error([401, 403].includes(response.status) ? "denied" : "offline");
	let size = 0;
	const parts = [];
	for await (const chunk of response.body) {
		size += chunk.length;
		if (size > 4 * 1024 * 1024) throw Error("oversize");
		parts.push(chunk);
	}
	return JSON.parse(Buffer.concat(parts).toString());
}
export async function identity(binding) {
	if (binding.kind === "compatible") return;
	const me = await get(binding, "/api/v1/auth/me");
	if (me.auth_method !== "api_key" || !me.identity?.sub || (binding.owner && me.identity.sub !== binding.owner))
		throw Error("denied");
	return me.identity.sub;
}
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
	try {
		const [kind, arg1, arg2] = process.argv.slice(2);
		if (!["scheduler", "compatible"].includes(kind)) throw Error();
		const data = JSON.parse(readFileSync(root + "/" + kind + ".json", "utf8"));
		let binding;
		let nonce;
		if (kind === "compatible" && data?.version === 2 && data.endpoints) {
			if (arg2) {
				binding = data.endpoints[arg1];
				nonce = arg2;
			} else {
				const all = Object.values(data.endpoints);
				binding = all.length === 1 ? all[0] : undefined;
				nonce = arg1;
			}
		} else {
			binding = data;
			nonce = arg1;
		}
		if (!binding || binding.nonce !== nonce || binding.disabled) throw Error();
		await identity(binding);
		process.stdout.write(binding.key);
	} catch {
		process.exitCode = 1;
	}
}
