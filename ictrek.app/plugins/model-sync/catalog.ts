// Only the explicitly approved Colima Magpie endpoint. Never inherit a proxy, credentials or redirects.
import { lookup } from "node:dns/promises";
import { get } from "node:http";
import { isDeepStrictEqual } from "node:util";

export const base = "http://host.docker.internal:3425/v1";
const address = "192.168.5.2";
export class CatalogError extends Error {}
export class TemporaryFailure extends CatalogError {}

export async function catalog(url: string, signal?: AbortSignal) {
	if (url !== base && url !== `${base}/`) throw new CatalogError("Unapproved address");
	const deadline = AbortSignal.timeout(8000);
	const stop = signal ? AbortSignal.any([signal, deadline]) : deadline;
	const target = new URL(`${url.replace(/\/$/, "")}/models`);
	const records = await Promise.race([
		lookup(target.hostname, { all: true }),
		new Promise<never>((_, reject) => {
			stop.addEventListener("abort", () => reject(new TemporaryFailure("Lookup timed out")), { once: true });
		}),
	]);
	if (records.length !== 1 || records[0].address !== address) throw new CatalogError("Colima address changed");
	stop.throwIfAborted();
	const body = await new Promise<Buffer>((resolve, reject) => {
		const request = get(
			target,
			{ agent: false, signal: stop, family: 4, lookup: (_name, _opts, done) => done(null, address, 4) },
			(response) => {
				response.on("error", reject);
				if (
					response.statusCode !== 200 ||
					!/^application\/json(?:;|$)/i.test(response.headers["content-type"] ?? "") ||
					response.headers["content-encoding"] ||
					response.headers.link
				) {
					const status = response.statusCode ?? 0;
					const Failure = status === 429 || status >= 500 ? TemporaryFailure : CatalogError;
					reject(new Failure(`Catalog rejected (HTTP ${status})`));
					response.destroy();
					return;
				}
				const chunks: Buffer[] = [];
				let bytes = 0;
				response.on("data", (chunk: Buffer) => {
					bytes += chunk.length;
					if (bytes > 4 * 1024 * 1024) {
						response.destroy(new CatalogError("Catalog too large"));
						return;
					}
					chunks.push(chunk);
				});
				response.on("end", () => resolve(Buffer.concat(chunks)));
			},
		);
		request.on("error", () => reject(new TemporaryFailure("Catalog unreachable")));
	});
	return parseCatalog(JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(body)));
}

function record(x: unknown): x is Record<string, unknown> {
	return typeof x === "object" && x !== null && !Array.isArray(x);
}
function clean(x: unknown): x is string {
	return (
		typeof x === "string" &&
		x.length > 0 &&
		x.length <= 256 &&
		x.trim() === x &&
		!/[\p{Cc}\p{Cf}<>]/u.test(x) &&
		!x.includes("://")
	);
}
function positive(x: unknown): x is number {
	return typeof x === "number" && Number.isSafeInteger(x) && x > 0;
}
export type Definition = {
	id: string;
	name: string;
	input: string[];
	reasoning?: boolean;
	thinkingLevelMap?: Record<string, string | null>;
	contextWindow?: number;
	maxTokens?: number;
};
export type Candidate = { id: string; hint: string; model?: Definition; fallbackName?: boolean };
export function parseCatalog(body: unknown) {
	if (
		!record(body) ||
		body.object !== "list" ||
		body.has_more !== false ||
		body.next ||
		body.next_cursor ||
		!Array.isArray(body.data) ||
		!body.data.length ||
		body.data.length > 2000
	)
		throw new CatalogError("Incomplete or empty Magpie catalog");
	const unique = new Map<string, Record<string, unknown>>();
	for (const row of body.data) {
		if (!record(row) || !clean(row.id) || ["__proto__", "constructor", "prototype"].includes(row.id))
			throw new CatalogError("Invalid model ID");
		const old = unique.get(row.id);
		if (old && !isDeepStrictEqual(old, row)) throw new CatalogError("Conflicting duplicate ID");
		unique.set(row.id, row);
	}
	return [...unique.keys()].sort().map((id) => convert(id, unique.get(id)!));
}

function convert(id: string, row: Record<string, unknown>): Candidate {
	const endpoints = row.native_endpoints;
	if (endpoints !== undefined && (!Array.isArray(endpoints) || !endpoints.includes("/v1/chat/completions")))
		return { id, hint: "No chat/completions route" };
	const modes = row.modalities;
	const tools = Array.isArray(row.supported_parameters) && row.supported_parameters.includes("tools");
	if (
		row.type !== "model" ||
		!record(modes) ||
		!Array.isArray(modes.input) ||
		!modes.input.includes("text") ||
		!Array.isArray(modes.output) ||
		!modes.output.includes("text") ||
		(!endpoints && !(clean(row.magpie_label) && tools))
	)
		return { id, hint: "Chat capability unknown" };
	const window = row.context_window ?? row.context_length;
	const output = row.max_output_tokens;
	if (
		(row.context_length !== undefined && row.context_length !== window) ||
		(window !== undefined && !positive(window)) ||
		(output !== undefined && (!positive(output) || (positive(window) && output > window)))
	)
		return { id, hint: "Conflicting token limits" };
	const model: Definition = {
		id,
		name: clean(row.display_name) ? row.display_name : clean(row.magpie_label) ? row.magpie_label : id,
		input: modes.input.includes("image") ? ["text", "image"] : ["text"],
	};
	if (positive(window)) model.contextWindow = window;
	if (positive(output)) model.maxTokens = output;
	if (typeof row.reasoning === "boolean") model.reasoning = row.reasoning;
	const levels = model.reasoning ? thinkingLevels(row) : undefined;
	if (levels) model.thinkingLevelMap = levels;
	const warning = model.reasoning && !levels ? " · no reliable effort list" : "";
	const route = /^(auto|group)\//.test(id) ? "Dynamic route · " : "";
	const tool =
		row.tool_call === false && tools
			? "conflict"
			: typeof row.tool_call === "boolean"
				? String(row.tool_call)
				: tools
					? "true"
					: "unknown";
	return {
		id,
		model,
		fallbackName: !clean(row.display_name) && !clean(row.magpie_label),
		hint: `${route}Tools ${tool} · pricing unverified${warning}`,
	};
}

// Pi defaults omitted keys through high to enabled. Every unsupported level needs an explicit null.
const levels = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];
function thinkingLevels(row: Record<string, unknown>) {
	let declared: Set<string> | undefined;
	for (const field of ["reasoning_levels", "supported_reasoning_levels"]) {
		const list = row[field];
		if (list === undefined) continue;
		if (!Array.isArray(list) || !list.length) return;
		const efforts = new Set<string>();
		for (const item of list) {
			const effort = field === "supported_reasoning_levels" && record(item) ? item.effort : item;
			if (!clean(effort)) return;
			efforts.add(effort);
		}
		if (declared && !isDeepStrictEqual(declared, efforts)) return;
		declared = efforts;
	}
	if (!declared) return;
	const map: Record<string, string | null> = {};
	for (const level of levels) {
		const effort = level === "off" && declared.has("none") ? "none" : level;
		map[level] = declared.has(effort) ? effort : null;
	}
	return Object.values(map).some(Boolean) ? map : undefined;
}
