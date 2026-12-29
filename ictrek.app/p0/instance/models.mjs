import { randomUUID } from "node:crypto";
import { readFileSync, mkdirSync, writeFileSync, renameSync, rmSync, readlinkSync, symlinkSync } from "node:fs";
import { homedir } from "node:os";
import { catalog, override } from "./catalog.mjs";
import { get, identity, root, local } from "./credentials.mjs";
import { policy } from "./network.mjs";

const kinds = ["scheduler", "compatible"];
const folder = homedir() + "/.config/pi/server/default";
const managedFile = root + "/providers.json";
const userFile = folder + "/models.json";
mkdirSync(root, { recursive: true, mode: 0o700 });

let schedulerBinding = null;
const compatibleBindings = new Map();
const errors = new Map();

const schedulerFile = root + "/scheduler.json";
const compatibleFile = root + "/compatible.json";
const errorKey = (kind, id) => (kind === "scheduler" ? "scheduler" : "compatible:" + id);

function atomic(path, value) {
	const tmp = path + "." + randomUUID();
	writeFileSync(tmp, JSON.stringify(value), { mode: 0o600, flag: "wx" });
	renameSync(tmp, path);
}

// Only create a new per-Pi link. Leave existing models.json (including JSONC) untouched.
function claim() {
	mkdirSync(folder, { recursive: true, mode: 0o700 });
	try {
		symlinkSync(managedFile, userFile);
	} catch (e) {
		if (e.code !== "EEXIST") throw e;
		try {
			if (readlinkSync(userFile) === managedFile) return;
		} catch {}
		throw Error("conflict");
	}
}

function compatibleProviderName(b, hostCounts) {
	const host = new URL(b.origin).host;
	return hostCounts.get(host) > 1 ? `Vi-Compatible (${host} · ${b.id.slice(-4)})` : `Vi-Compatible (${host})`;
}

function publish() {
	const providers = {};
	if (schedulerBinding && !schedulerBinding.disabled && schedulerBinding.rows.length) {
		const visible = schedulerBinding.rows.filter((row) => row.local || schedulerBinding.allowCloud);
		if (visible.length) {
			providers["V-Scheduler"] = {
				api: "openai-completions",
				baseUrl: schedulerBinding.origin + "/v1",
				apiKey: "!/usr/local/bin/node /opt/pi/credentials.mjs scheduler " + schedulerBinding.nonce,
				models: visible.map((row) =>
					override(
						row.model,
						Object.hasOwn(schedulerBinding.overrides, row.model.id) ? schedulerBinding.overrides[row.model.id] : {},
					),
				),
			};
		}
	}
	const activeCompat = [...compatibleBindings.values()].filter((b) => !b.disabled && b.rows.length);
	const hostCounts = new Map();
	for (const b of activeCompat) {
		const host = new URL(b.origin).host;
		hostCounts.set(host, (hostCounts.get(host) ?? 0) + 1);
	}
	for (const b of activeCompat) {
		const name = compatibleProviderName(b, hostCounts);
		providers[name] = {
			api: "openai-completions",
			baseUrl: b.origin + "/v1",
			apiKey: "!/usr/local/bin/node /opt/pi/credentials.mjs compatible " + b.id + " " + b.nonce,
			models: b.rows.map((row) =>
				override(row.model, Object.hasOwn(b.overrides, row.model.id) ? b.overrides[row.model.id] : {}),
			),
		};
	}
	const output = { providers };
	try {
		if (readFileSync(managedFile, "utf8") === JSON.stringify(output)) return;
	} catch (e) {
		if (e.code !== "ENOENT") throw e;
	}
	atomic(managedFile, output);
}

function saveScheduler(b) {
	claim();
	atomic(schedulerFile, b);
	schedulerBinding = b;
	publish();
}

function persistCompatible() {
	if (!compatibleBindings.size) {
		rmSync(compatibleFile, { force: true });
	} else {
		atomic(compatibleFile, { version: 2, endpoints: Object.fromEntries(compatibleBindings) });
	}
}

function saveCompatible(b) {
	claim();
	compatibleBindings.set(b.id, b);
	persistCompatible();
	publish();
}

function makeEndpointId(origin) {
	const host = new URL(origin).hostname.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 24) || "ep";
	return host + "-" + randomUUID().slice(0, 8);
}

try {
	schedulerBinding = JSON.parse(readFileSync(schedulerFile, "utf8"));
} catch (e) {
	if (e.code !== "ENOENT") errors.set("scheduler", "Cannot read binding");
}

try {
	const raw = JSON.parse(readFileSync(compatibleFile, "utf8"));
	if (raw?.version === 2 && raw.endpoints && typeof raw.endpoints === "object") {
		for (const [id, b] of Object.entries(raw.endpoints)) {
			if (b && typeof b === "object") compatibleBindings.set(id, { ...b, id, kind: "compatible" });
		}
	} else if (raw?.origin && raw?.key) {
		const id = raw.id || makeEndpointId(raw.origin);
		compatibleBindings.set(id, { ...raw, id, kind: "compatible" });
	}
} catch (e) {
	if (e.code !== "ENOENT") errors.set("compatible:default", "Cannot read binding");
}

if (schedulerBinding || compatibleBindings.size) {
	try {
		claim();
		publish();
	} catch {
		if (schedulerBinding) errors.set("scheduler", "Existing models.json or invalid binding");
		for (const id of compatibleBindings.keys()) errors.set(errorKey("compatible", id), "Existing models.json or invalid binding");
	}
}

function endpoint(raw, kind) {
	if (!raw && kind === "scheduler") return local;
	const url = new URL(raw);
	if (url.username || url.password || url.search || url.hash || url.protocol !== "https:") throw Error("address");
	if (kind === "scheduler" && url.pathname !== "/") throw Error("address");
	return url.href.replace(/\/$/, "").replace(/\/v1$/, "");
}

function resolveCompatible(input) {
	const id = typeof input.endpoint === "string" ? input.endpoint.trim() : "";
	if (id === "__new__") return undefined;
	if (id) return compatibleBindings.get(id);
	if (compatibleBindings.size === 1) return [...compatibleBindings.values()][0];
	if (input.action === "status" && compatibleBindings.size > 0) return [...compatibleBindings.values()][0];
	return undefined;
}

async function sync(b) {
	const key = errorKey(b.kind, b.id);
	try {
		const owner = await identity(b);
		const rows = catalog(
			await get(b, b.kind === "scheduler" ? "/api/v1/models" : "/v1/models"),
			b.kind === "scheduler",
		);
		const updated = { ...b, owner, rows, last: Date.now(), disabled: false };
		if (b.kind === "scheduler") saveScheduler(updated);
		else saveCompatible(updated);
		errors.delete(key);
	} catch (e) {
		const current = b.kind === "scheduler" ? schedulerBinding : compatibleBindings.get(b.id);
		if (current === b) {
			errors.set(key, e.message === "denied" ? "Authorization required" : "Sync failed · cached");
			if (e.message === "denied") {
				const disabled = { ...b, disabled: true, nonce: randomUUID() };
				if (b.kind === "scheduler") saveScheduler(disabled);
				else saveCompatible(disabled);
			}
		}
		throw e;
	}
}

function summarizeEndpoints() {
	return [...compatibleBindings.values()].map((b) => ({
		id: b.id,
		origin: new URL(b.origin).origin,
		bound: true,
		auto: !!b.auto,
		disabled: !!b.disabled,
		error: errors.get(errorKey("compatible", b.id)),
		count: b.rows?.length ?? 0,
		last: b.last,
	}));
}

async function perform(input) {
	const { action, kind } = input;
	if (!kinds.includes(kind)) throw Error("kind");
	const b = kind === "scheduler" ? schedulerBinding : resolveCompatible(input);
	let activeId = b?.id;

	if (action === "bind") {
		if (!/^[!-~]{4,4096}$/.test(input.key ?? "")) throw Error("key");
		const origin = endpoint(input.url, kind);
		if (kind === "scheduler") {
			if (b?.managed && b.managed !== input.previous) throw Error("unbind");
			if (input.managed && b && !b.managed) throw Error("unbind");
			await sync({
				kind: "scheduler",
				origin,
				key: input.key,
				managed: input.managed,
				expires: input.expires,
				nonce: randomUUID(),
				overrides: b?.origin === origin ? b.overrides : {},
				auto: true,
				allowCloud: b?.origin === origin ? !!b.allowCloud : false,
			});
		} else {
			let target = b;
			if (!target && input.endpoint !== "__new__") {
				target = [...compatibleBindings.values()].find((item) => item.origin === origin);
			}
			const id = target?.id ?? makeEndpointId(origin);
			activeId = id;
			await sync({
				kind: "compatible",
				id,
				origin,
				key: input.key,
				nonce: randomUUID(),
				overrides: target?.origin === origin ? target.overrides : {},
				auto: !!input.auto,
			});
		}
	} else if (action === "unbind") {
		if (kind === "scheduler") {
			if (input.previous && b?.managed !== input.previous) throw Error("binding");
			rmSync(schedulerFile, { force: true });
			schedulerBinding = null;
			errors.delete("scheduler");
			publish();
		} else {
			if (!b) throw Error("binding");
			compatibleBindings.delete(b.id);
			errors.delete(errorKey("compatible", b.id));
			persistCompatible();
			publish();
			activeId = undefined;
		}
	} else if (action === "mode") {
		await policy(input.mode);
	} else if (action === "cloud" && b && kind === "scheduler") {
		saveScheduler({ ...b, allowCloud: !b.allowCloud });
	} else if (action === "automatic" && b && kind === "compatible") {
		saveCompatible({ ...b, auto: !b.auto });
	} else if (action === "sync" && b) {
		await sync(b);
	} else if (action === "override" && b) {
		const row = b.rows.find((x) => x.model.id === input.id);
		if (!row) throw Error("model");
		const fields = JSON.parse(input.fields);
		override(row.model, fields);
		const updated = { ...b, overrides: { ...b.overrides, [input.id]: fields } };
		if (kind === "scheduler") saveScheduler(updated);
		else saveCompatible(updated);
	} else if (action === "test" && b && !b.disabled && b.rows.some((x) => x.model.id === input.id)) {
		await identity(b);
		const reply = await get(b, "/v1/chat/completions", {
			method: "POST",
			body: JSON.stringify({ model: input.id, messages: [{ role: "user", content: "Reply OK" }], max_tokens: 32 }),
		});
		if (!reply.choices?.length) throw Error("model");
	} else if (action !== "status") throw Error("binding");

	const current =
		kind === "scheduler"
			? schedulerBinding
			: activeId
				? compatibleBindings.get(activeId)
				: input.endpoint === "__new__"
					? undefined
					: resolveCompatible({ ...input, action: "status" });

	const cloudCount = kind === "scheduler" ? (current?.rows.filter((r) => !r.local).length ?? 0) : 0;
	const localCount = kind === "scheduler" ? (current?.rows.filter((r) => r.local).length ?? 0) : 0;

	return {
		mode: await policy().catch(() => "unavailable"),
		endpoint: current?.id,
		endpoints: kind === "compatible" ? summarizeEndpoints() : undefined,
		bound: !!current,
		managed: current?.managed,
		expires: current?.expires,
		origin:
			current?.origin === local ? "V-Scheduler" : current?.origin ? new URL(current.origin).origin : undefined,
		last: current?.last,
		error: current ? errors.get(errorKey(kind, current.id)) : kind === "scheduler" ? errors.get("scheduler") : undefined,
		disabled: current?.disabled,
		auto: current?.auto,
		allowCloud: kind === "scheduler" ? !!current?.allowCloud : undefined,
		cloudCount: kind === "scheduler" ? cloudCount : undefined,
		localCount: kind === "scheduler" ? localCount : undefined,
		overrides: current?.overrides ?? {},
		rows:
			current?.rows.map(({ model }) =>
				override(model, Object.hasOwn(current.overrides, model.id) ? current.overrides[model.id] : {}),
			) ?? [],
	};
}

let queue = Promise.resolve();
export function update(input) {
	// A slow model must not delay network isolation or revocation.
	if (input.action === "mode" || input.action === "test" || input.action === "status") return perform(input);
	const result = queue.then(() => perform(input));
	queue = result.catch(() => {});
	return result;
}
export function refresh() {
	if (schedulerBinding?.auto && !schedulerBinding.disabled) update({ kind: "scheduler", action: "sync" }).catch(() => {});
	for (const b of compatibleBindings.values()) {
		if (b.auto && !b.disabled) update({ kind: "compatible", endpoint: b.id, action: "sync" }).catch(() => {});
	}
}
setInterval(refresh, 600000).unref();
