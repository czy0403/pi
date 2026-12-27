import assert from "node:assert/strict";
import test from "node:test";
import { base, catalog, parseCatalog } from "../catalog.ts";
import { merge, routesPreserved } from "../merge.ts";

const row = {
	id: "group/kimi-flash",
	type: "model",
	magpie_label: "Kimi",
	supported_parameters: ["tools"],
	modalities: { input: ["text", "image"], output: ["text"] },
	context_length: 1000000,
	max_output_tokens: 128000,
	reasoning: true,
};
const list = { object: "list", has_more: false, data: [row] };
const items = parseCatalog(list);
const config = { models: [{ id: "manual", api: "other", name: "Custom" }], modelOverrides: {} };
const plan = { selected: [row.id], managed: [] };
test("refuses partial or inconsistent catalogs", () => {
	for (const data of [[], [row, { ...row, reasoning: false }], [{ ...row, id: " x" }]])
		assert.throws(() => parseCatalog({ ...list, data }));
	assert.throws(() => parseCatalog({ ...list, has_more: true }));
	assert.equal(parseCatalog({ ...list, data: [row, row] }).length, 1);
});
test("route and capability checks, whitelist", () => {
	for (const patch of [
		{ native_endpoints: ["/v1/responses"] },
		{ context_window: 1000 },
		{ modalities: {} },
		{ max_output_tokens: 2000000 },
	])
		assert.equal(parseCatalog({ ...list, data: [{ ...row, ...patch }] })[0].model, undefined);
	const [entry] = parseCatalog({ ...list, data: [{ ...row, headers: {}, api: "other", pricing: { prompt: "1" } }] });
	assert.deepEqual(entry.model, {
		id: row.id,
		name: "Kimi",
		input: ["text", "image"],
		contextWindow: 1000000,
		maxTokens: 128000,
		reasoning: true,
	});
});
test("manual definitions, overrides and routes survive", () => {
	const first = merge(config, items, plan);
	assert.equal(first.models[0], config.models[0]);
	assert.ok(routesPreserved(config.models, first.models));
	assert.ok(!routesPreserved(config.models, [...first.models, { id: "x", api: "other" }]));
	assert.equal(merge({ ...config, models: first.models }, items, plan).changed, false);
	assert.equal(merge({ ...config, modelOverrides: { [row.id]: {} } }, items, plan).changed, false);
});
test("repeat, manual edits, deletion and missing IDs", () => {
	const first = merge(config, items, plan);
	const next = { ...plan, managed: first.managed };
	assert.equal(merge({ ...config, models: first.models }, items, next).changed, false);
	assert.equal(merge(config, items, next).changed, false);
	const edited = { ...config, models: [{ ...first.models[1], name: "mine" }] };
	const update = merge(
		edited,
		parseCatalog({ ...list, data: [{ ...row, display_name: "new", reasoning: false }] }),
		next,
	);
	assert.equal(update.models[0].name, "mine");
	assert.equal(update.models[0].reasoning, false);
	assert.deepEqual(update.managed[0].manual, ["name"]);
	assert.equal(merge(edited, [], next).managed[0].missing, 1);
});

test("rejects alternative targets before network access", async () => {
	for (const address of [
		`${base}?auth`,
		`${base}#fragment`,
		`${base}/../v1`,
		base.replace("host", "other"),
		base.replace("http://", "http://user@"),
	]) {
		await assert.rejects(catalog(address), /Unapproved address/);
	}
});
test("only selected models are added and absence cannot erase metadata", () => {
	assert.equal(merge(config, items, { ...plan, selected: [] }).changed, false);
	const first = merge(config, items, plan);
	const next = { ...plan, managed: first.managed };
	const sparse = parseCatalog({
		...list,
		data: [{ id: row.id, type: "model", modalities: row.modalities, native_endpoints: ["/v1/chat/completions"] }],
	});
	assert.equal(merge({ ...config, models: first.models }, sparse, next).changed, false);
	const override = { ...first.models[1], baseUrl: "local" };
	const changed = parseCatalog({ ...list, data: [{ ...row, reasoning: false }] });
	assert.equal(merge({ ...config, models: [override] }, changed, next).changed, false);
});

function efforts(levels: string[]) {
	return parseCatalog({
		...list,
		data: [
			{
				...row,
				reasoning_levels: levels,
				supported_reasoning_levels: levels.toReversed().map((effort) => ({ effort })),
			},
		],
	});
}
test("maps each declared effort and explicitly hides Pi defaults", () => {
	for (const allowed of [["none", "low", "high", "max"], ["high"], ["low", "medium", "high", "xhigh", "max"]]) {
		const map = efforts(allowed)[0].model?.thinkingLevelMap;
		assert.ok(map);
		assert.deepEqual(Object.keys(map), ["off", "minimal", "low", "medium", "high", "xhigh", "max"]);
		assert.deepEqual(Object.values(map).filter(Boolean), allowed);
		assert.equal(map.off, allowed.includes("none") ? "none" : null);
	}
});
test("unknown, conflicting and absent declarations never erase the last map", () => {
	const first = merge(config, efforts(["high"]), plan);
	for (const patch of [
		{},
		{ reasoning_levels: [] },
		{ reasoning_levels: ["ultra"] },
		{ reasoning_levels: ["high"], supported_reasoning_levels: [{ effort: "max" }] },
	]) {
		const sparse = parseCatalog({ ...list, data: [{ ...row, ...patch }] });
		assert.equal(
			merge({ ...config, models: first.models }, sparse, { ...plan, managed: first.managed }).changed,
			false,
		);
	}
});
test("backfills only managed models and preserves manual maps on later syncs", () => {
	const first = merge(config, items, plan);
	const next = { ...plan, managed: first.managed };
	const current = { ...config, models: first.models };
	const added = merge(current, efforts(["high"]), next);
	assert.ok(added.changed);
	assert.equal(
		merge({ ...config, models: added.models }, efforts(["high"]), { ...plan, managed: added.managed }).changed,
		false,
	);
	assert.ok(
		merge({ ...config, models: added.models }, efforts(["low", "max"]), { ...plan, managed: added.managed }).changed,
	);
	const custom = { ...config, models: [{ ...first.models[1], thinkingLevelMap: { high: "custom" } }] };
	for (const managed of [first.managed, added.managed]) {
		const result = merge(custom, efforts(["low", "max"]), { ...plan, managed });
		assert.equal(result.changed, false);
		assert.deepEqual(result.managed[0].manual, ["thinkingLevelMap"]);
	}
});
