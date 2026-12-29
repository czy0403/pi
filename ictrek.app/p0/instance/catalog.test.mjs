import test from "node:test";
import assert from "node:assert/strict";
import { catalog, override } from "./catalog.mjs";

test("qualified chat models only, with local tool support ranked first", () => {
	const chat = { endpoints: ["chat_completions"], capabilities: ["chat"] };
	const list = catalog(
		{
			models: [
				{ ...chat, qualified: "cloud/a" },
				{ ...chat, qualified: "local/a", upstream_kind: "local", capabilities: ["chat", "tools", "vision"] },
				{ ...chat, qualified: "auto" },
				{ qualified: "voice/a", capabilities: ["speech"] },
				{ ...chat, qualified: "manual/glm-ocr:q8_0", capabilities: ["chat", "ocr", "vision"], endpoints: ["chat_completions", "ocr"] },
				{ ...chat, qualified: "v-scheduler/ollama-qa/paddleocr-vl:latest", upstream_kind: "local", capabilities: ["chat", "completion", "vision"] },
				{ ...chat, qualified: "v-scheduler/ollama-qa/hf.co/PaddlePaddle/PaddleOCR-VL-1.6-GGUF:latest", upstream_kind: "local", capabilities: ["chat", "completion", "vision"] },
			],
		},
		true,
	);
	assert.deepEqual(
		list.map((x) => x.model.id),
		["local/a", "cloud/a"],
	);
	assert.deepEqual(list[0].model.input, ["text", "image"]);
	assert.equal(list[1].local, false);

	const compat = catalog(
		{
			data: [
				{ id: "qwen3-coder", type: "chat" },
				{ id: "PaddleOCR-VL-1.6", type: "chat" },
				{ id: "deepseek-ocr", type: "chat" },
				{ id: "text-embedding-3" },
			],
		},
		false,
	);
	assert.deepEqual(
		compat.map((x) => x.model.id),
		["qwen3-coder"],
	);
});
test("overrides cannot replace identity, credentials or routing", () => {
	const model = { id: "a", name: "a" };
	for (const k of ["id", "baseUrl", "apiKey", "headers", "local", "api"])
		assert.throws(() => override(model, { [k]: "target" }));
	assert.equal(override(model, { contextWindow: 4096 }).contextWindow, 4096);
	assert.deepEqual(override(model, {}), model);
});
test("reject ambiguous catalog", () => {
	assert.throws(() => catalog({ data: [{ id: "a" }, { id: "a" }] }, false));
	assert.throws(() => catalog({ error: "bad" }, true));
});
test("tool opt-out changes request fields and can be undone without extra parameters", () => {
	const model = { id: "a", name: "a · Local · Tools ?" };
	const disabled = override(model, { tools: false });
	assert.deepEqual(disabled.samplingParams, { tools: [], tool_choice: "none" });
	assert.equal(disabled.name, "a · Local · Tools off");
	assert.equal(override(model, { tools: true }).samplingParams, undefined);
	assert.throws(() => override(model, { samplingParams: { model: "other" } }));
	assert.deepEqual(override(model, {}), model);
});
