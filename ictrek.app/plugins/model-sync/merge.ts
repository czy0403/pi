// Compute the preview and the write from the same allowlist. Deletion is never a sync action.
import { isDeepStrictEqual } from "node:util";
import type { ProviderConfigView } from "@earendil-works/pi-roam/v1/providers";
import type { Candidate, Definition } from "./catalog.ts";
import type { Plan } from "./store.ts";

export function merge(
	config: Pick<ProviderConfigView, "models" | "modelOverrides">,
	catalog: Candidate[],
	plan: Pick<Plan, "selected" | "managed">,
) {
	const models = [...config.models];
	const indices = new Map(models.map((m, i) => [m.id, i]));
	const owned = new Map(plan.managed.map((m) => [m.model.id, m]));
	const selected = new Set(plan.selected);
	const managed: Plan["managed"] = [];
	const rows = [];
	for (const { id, hint, model, fallbackName } of catalog) {
		const index = indices.get(id);
		const before = owned.get(id);
		const currentModel = index === undefined ? undefined : models[index];
		const protect =
			Object.hasOwn(config.modelOverrides, id) ||
			(currentModel !== undefined &&
				(!before ||
					currentModel.baseUrl !== undefined ||
					currentModel.api !== undefined ||
					currentModel.headers !== undefined));
		let action = "Skipped";
		let available = false;
		if (protect) action = "Manual";
		else if (before && index === undefined) action = "Removed locally";
		else if (model) {
			available = true;
			if (index === undefined) {
				action = "Add";
				if (selected.has(id)) {
					models.push({ ...model });
					managed.push({ model, missing: 0, manual: [] });
				}
			} else if (before) {
				const current = models[index];
				const manual = new Set(before.manual);
				const next = { ...current };
				const baseline = { ...before.model };
				const changes = [];
				for (const field of [
					"name",
					"input",
					"contextWindow",
					"maxTokens",
					"reasoning",
					"thinkingLevelMap",
				] as const) {
					if (!isDeepStrictEqual(current[field], before.model[field])) manual.add(field);
					if (field === "thinkingLevelMap" && manual.has("reasoning")) continue;
					if (field === "name" && fallbackName) continue;
					if (manual.has(field) || model[field] === undefined || isDeepStrictEqual(current[field], model[field]))
						continue;
					changes.push(
						field === "thinkingLevelMap"
							? `levels (${shownLevels(before.model)} → ${shownLevels(model)})`
							: `${field} (${before.model[field] ?? "default"} → ${model[field]})`,
					);
					Object.assign(next, { [field]: model[field] });
					Object.assign(baseline, { [field]: model[field] });
				}
				if (
					typeof next.contextWindow === "number" &&
					typeof next.maxTokens === "number" &&
					next.maxTokens > next.contextWindow
				) {
					action = "Conflicting limits";
					available = false;
				} else {
					action = changes.length ? `Update ${changes.join(", ")}` : "Unchanged";
					if (manual.size) action += ` · manual ${[...manual].join(", ")}`;
					if (selected.has(id)) {
						models[index] = next;
						managed.push({ model: baseline, manual: [...manual], missing: 0 });
					}
				}
			}
		}
		if (before && managed.at(-1)?.model.id !== id) managed.push({ ...before, missing: 0 });
		rows.push({
			id,
			action,
			hint,
			available,
			selected: available && selected.has(id),
			detail: model ? describe(model) : "",
		});
	}
	const seen = new Set(catalog.map((c) => c.id));
	for (const previous of plan.managed) {
		if (seen.has(previous.model.id)) continue;
		const missing = previous.missing + 1;
		managed.push({ ...previous, missing });
		rows.push({
			id: previous.model.id,
			action: missing >= 2 ? "Missing · review" : "Missing",
			hint: "Kept locally",
			available: false,
			selected: false,
			detail: "",
		});
	}
	return { rows, models, managed, changed: !isDeepStrictEqual(models, config.models) };
}

function shownLevels(m: Definition) {
	return m.thinkingLevelMap
		? Object.keys(m.thinkingLevelMap)
				.filter((key) => m.thinkingLevelMap?.[key])
				.join("/")
		: "default";
}

function describe(m: Definition) {
	return [
		m.name,
		m.input.join("+"),
		`context ${m.contextWindow ?? "default"}`,
		`output ${m.maxTokens ?? "default"}`,
		`reasoning ${m.reasoning ?? "default"}`,
		`levels ${shownLevels(m)}`,
	].join(" · ");
}

// Existing routes must stay in their original order. No appended model may introduce a route.
export function routesPreserved(before: ProviderConfigView["models"], after: ProviderConfigView["models"]) {
	return (
		after.length >= before.length &&
		after.every((m, i) => {
			const old = before[i];
			return old
				? m.id === old.id &&
						m.api === old.api &&
						m.baseUrl === old.baseUrl &&
						isDeepStrictEqual(m.headers, old.headers)
				: m.api === undefined && m.baseUrl === undefined && m.headers === undefined;
		})
	);
}
