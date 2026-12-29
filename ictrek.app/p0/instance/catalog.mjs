const ocrPattern = /(?:^|[-_/.])ocr(?:[-_/.:]|$)|(?:paddle|glm|deepseek|got|dots|surya|olm|nanonets)[-_.]?ocr/i;

// The model identifier is a routing key. Never drop an upstream or choose Auto.
export function catalog(data, scheduler) {
	const rows = scheduler ? data.models : data.data;
	if (!Array.isArray(rows) || rows.length > 5000) throw Error("catalog");
	const list = new Map();
	for (const row of rows) {
		const id = scheduler ? row?.qualified : row?.id;
		if (
			typeof id !== "string" ||
			!id ||
			id.length > 512 ||
			/[\s\x00-\x1f]/.test(id) ||
			/^(auto|group)(\/|$)/i.test(id)
		)
			continue;
		const caps = Array.isArray(row.capabilities) ? row.capabilities : [];
		const endpoints = Array.isArray(row.endpoints) ? row.endpoints : [];
		if (caps.includes("ocr") || endpoints.includes("ocr") || ocrPattern.test(id)) continue;
		if (scheduler && (!caps.includes("chat") || !endpoints.includes("chat_completions"))) continue;
		if (
			!scheduler &&
			((row.type && !["chat", "text", "language"].includes(row.type)) ||
				/embedding|rerank|whisper|image-gen/i.test(id))
		)
			continue;
		const local = scheduler && row.upstream_kind === "local";
		const tools = caps.includes("tools") || row.supported_parameters?.includes("tools") === true;
		const vision = caps.includes("vision") || row.architecture?.input_modalities?.includes("image") === true;
		const thinking = caps.includes("thinking") || row.reasoning === true;
		const name = [
			id,
			local ? "Local" : row.upstream_kind === "cloud" ? "Cloud" : "Location ?",
			tools ? "Tools" : "Tools ?",
			vision ? "Vision" : "",
			thinking ? "Thinking" : "",
		]
			.filter(Boolean)
			.join(" · ");
		const model = { id, name, input: vision ? ["text", "image"] : ["text"], reasoning: thinking };
		for (const [field, value] of [
			["contextWindow", row.context_window ?? row.context_length],
			["maxTokens", row.max_tokens ?? row.max_output_tokens],
		]) {
			if (Number.isSafeInteger(value) && value > 0) model[field] = value;
		}
		if (list.has(id)) throw Error("duplicate model");
		list.set(id, { model, local, tools });
	}
	return [...list.values()].sort((a, b) => Number(b.local) - Number(a.local) || Number(b.tools) - Number(a.tools));
}

export function override(model, fields) {
	if (!fields || typeof fields !== "object" || Array.isArray(fields)) throw Error("invalid override");
	const out = { ...model };
	for (const [k, v] of Object.entries(fields)) {
		if (k === "name" && typeof v === "string" && v.trim() && v.length < 160)
			out.name = v.trim() + " · " + model.name;
		else if (["maxTokens", "contextWindow"].includes(k) && Number.isSafeInteger(v) && v > 0) out[k] = v;
		else if (k === "reasoning" && typeof v === "boolean") out.reasoning = v;
		else if (k === "vision" && typeof v === "boolean") out.input = v ? ["text", "image"] : ["text"];
		else if (k === "tools" && typeof v === "boolean") {
			// Pi merges samplingParams last. Never let a user supply an arbitrary request body.
			if (!v) out.samplingParams = { tools: [], tool_choice: "none" };
			out.name = out.name.replace(/ · Tools( \?)?(?= · |$)/, "") + (v ? " · Tools enabled" : " · Tools off");
		} else if (
			k === "thinkingLevelMap" &&
			v &&
			typeof v === "object" &&
			!Array.isArray(v) &&
			Object.entries(v).every(
				([key, value]) =>
					["off", "minimal", "low", "medium", "high", "xhigh", "max"].includes(key) &&
					(value === null || (typeof value === "string" && /^[a-z]{1,16}$/.test(value))),
			)
		)
			out[k] = v;
		else throw Error("invalid override");
	}
	return out;
}
