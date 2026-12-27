import { createHash, randomUUID } from "node:crypto";
import { isDeepStrictEqual } from "node:util";
import {
	type Ctx,
	contribute,
	defineFacet,
	idOf,
	type PersonId,
	type PiRoamPrincipal,
	sleep,
	type ThingId,
	ThingsList,
	withAbortSignal,
} from "@earendil-works/pi-roam/v1";
import { CompatibleKind } from "@earendil-works/pi-roam/v1/providers";
import { admitOwner, callerKey, ServerRuntime, Things, thingServer } from "@earendil-works/pi-roam/v1/server";
import { base, type Candidate, CatalogError, catalog, TemporaryFailure } from "./catalog.ts";
import { Panel, type Report, SettingsKind, sync } from "./contract.ts";
import { merge, routesPreserved } from "./merge.ts";
import { type Plan, Store, serveStore } from "./store.ts";

type Context = Ctx<PiRoamPrincipal>;

async function targets(person: PersonId, ctx: Context, only?: ThingId) {
	const things = await ctx.get(Things, {});
	if ((await things.owner({}, ctx)) !== person || things.restoring.value) throw Error("Owner required");
	const workspace = await things.pi({}, ctx);
	const list = await ctx.get(ThingsList, { workspace, kind: CompatibleKind.name, from: "" });
	const watch = await list.list.watch(ctx);
	const rows = watch.value.rows;
	await watch.stop();
	const result = [];
	for (const row of rows) {
		const thing = idOf(CompatibleKind, row);
		if (!thing || row.hidden || (only && only !== thing)) continue;
		const answer = await things.answerOf(
			{ workspace, thing, callerKey: callerKey({ kind: "person", person, name: "" }) },
			ctx,
		);
		if (answer?.kind !== CompatibleKind.name || answer.depth !== 0 || !answer.ticks.includes("configure")) continue;
		const kept = await things.keptOf({ thing }, ctx);
		const ref = await ctx.get(CompatibleKind.contract, { workspace, thing });
		const config = ref.config?.value;
		if (!config) {
			ref.release();
			continue;
		}
		const { baseUrl, api } = config.connection;
		const local = baseUrl === base || baseUrl === `${base}/`;
		const allowed =
			local &&
			api === "openai-completions" &&
			!kept &&
			ref.source.value.kind === "stored" &&
			ref.info.value.status === "signedIn" &&
			!ref.problem.value &&
			!config.problems.length &&
			!config.headers.some((h) => h.kind === "config-value");
		const summary = [
			local ? baseUrl : "Unsupported address",
			api,
			ref.source.value.kind,
			ref.info.value.status,
			kept ? "file" : "app",
			`${config.models.length} models`,
			`${Object.keys(config.modelOverrides).length} overrides`,
			`${config.headers.length} headers`,
		].join(" · ");
		result.push({ endpoint: { thing, name: answer.name, summary, allowed }, workspace, ref, config });
	}
	return result;
}

const period = 6 * 60 * 60 * 1000;
function digest(items: Candidate[]) {
	return createHash("sha256").update(JSON.stringify(items)).digest("hex");
}
function report(message: string): Report {
	return { message, rows: [] };
}
function failure(e: unknown) {
	return e instanceof CatalogError ? e.message : "Sync failed. Check connection and review the endpoint.";
}
function status(p: Plan | null) {
	if (!p) return "Not bound";
	return [
		p.status,
		p.last ? `Attempt ${new Date(p.last).toISOString()}` : "",
		p.success ? `Success ${new Date(p.success).toISOString()}` : "",
		p.next ? `Next ${new Date(p.next).toISOString()}` : "Stopped",
	]
		.filter(Boolean)
		.join(" · ");
}
async function target(person: PersonId, thing: ThingId, ctx: Context) {
	const t = (await targets(person, ctx, thing)).find((t) => t.endpoint.thing === thing);
	if (!t?.endpoint.allowed) throw new CatalogError("Check endpoint, login and permissions");
	return t;
}
async function checked(thing: ThingId, p: Plan, ctx: Context) {
	const t = await target(p.person, thing, ctx);
	if (t.workspace !== p.workspace || t.config.connection.baseUrl !== p.url || t.config.revision !== p.revision)
		throw new CatalogError("Configuration changed. Preview again.");
	return t;
}

export default defineFacet((host) => {
	serveStore(host);
	thingServer(host, SettingsKind, { implement: () => ({}) });
	const previews = new Map<ThingId, { token: string; expires: number; plan: Plan; available: Set<string> }>();
	const active = new Map<ThingId, { person: PersonId; controller: AbortController }>();
	host.serve(
		Panel,
		(_params, principal, _admitted, self) => {
			if (principal.kind !== "person") throw Error("Owner required");
			const { person } = principal;
			const store = self.get(Store, {});
			const runtime = self.registry(ServerRuntime);
			function run(thing: ThingId, ctx: Context, task: () => Promise<Report>): Promise<Report> {
				return navigator.locks
					.request(`${runtime.value.dataDir}/ictrek.model-sync/${thing}`, async () => {
						ctx.abortSignal?.throwIfAborted();
						return task();
					})
					.catch((e) => report(failure(e)));
			}
			return {
				list: async (_, ctx) =>
					Promise.all(
						(await targets(person, ctx)).map(async (t) => {
							const plan = await store.read({ thing: t.endpoint.thing }, ctx);
							return { ...t.endpoint, status: status(plan), bound: !!plan };
						}),
					),
				preview: ({ thing }, ctx) =>
					run(thing, ctx, async () => {
						previews.delete(thing);
						const t = await target(person, thing, ctx);
						const old = await store.read({ thing }, ctx);
						const url = t.config.connection.baseUrl!;
						if (old && (old.workspace !== t.workspace || old.url !== url || old.person !== person))
							return report("Unbind before changing target");
						const items = await catalog(url, ctx.abortSignal);
						const plan: Plan = {
							workspace: t.workspace,
							person,
							url,
							revision: t.config.revision,
							selected: old?.selected ?? [],
							managed: old?.managed ?? [],
							next: 0,
							last: 0,
							success: old?.success ?? 0,
							status: "Queued",
							repeat: false,
							generation: randomUUID(),
							digest: digest(items),
						};
						await checked(thing, plan, ctx);
						const { rows } = merge(t.config, items, plan);
						const token = randomUUID();
						previews.set(thing, {
							token,
							expires: Date.now() + 300000,
							plan,
							available: new Set(rows.filter((r) => r.available).map((r) => r.id)),
						});
						return {
							message:
								items.length +
								" discovered · " +
								rows.filter((r) => r.available).length +
								" eligible · inference permission unknown",
							token,
							rows,
						};
					}),
				approve: ({ thing, token, selected, repeat }, ctx) =>
					run(thing, ctx, async () => {
						const preview = previews.get(thing);
						previews.delete(thing);
						if (
							!preview ||
							preview.token !== token ||
							preview.plan.person !== person ||
							Date.now() > preview.expires ||
							!selected.length ||
							selected.some((id) => !preview.available.has(id))
						)
							return report("Invalid selection or expired preview");
						await checked(thing, preview.plan, ctx);
						await store.save(
							{ thing, plan: { ...preview.plan, selected: [...new Set(selected)], repeat, next: Date.now() } },
							ctx,
						);
						return report("Queued. Check endpoints for the result.");
					}),
				control: ({ thing, action }, ctx) => {
					const task = active.get(thing);
					if (task?.person === person && (action === "Pause" || action === "Unbind")) task.controller.abort();
					return run(thing, ctx, async () => {
						previews.delete(thing);
						const plan = await store.read({ thing }, ctx);
						if (!plan || plan.person !== person) return report("No binding");
						if (action === "Unbind") {
							await store.save({ thing, plan: null }, ctx);
							return report("Unbound. Imported models kept.");
						}
						if (action === "Sync now") {
							if (plan.pending) return report("Review interrupted write first");
							await checked(thing, plan, ctx);
							await store.save({ thing, plan: { ...plan, next: Date.now(), status: "Queued" } }, ctx);
							return report("Queued");
						}
						if (action !== "Pause") return report("Unknown action");
						await store.save({ thing, plan: { ...plan, next: 0, repeat: false, status: "Paused" } }, ctx);
						return report("Paused");
					});
				},
			};
		},
		{ admit: admitOwner },
	);

	contribute(host, sync.id("scheduler"), (self) => {
		const runtime = self.registry(ServerRuntime);
		const store = self.get(Store, {});
		self.onLive(async (ctx) => {
			while (!ctx.abortSignal?.aborted) {
				for (const [key, preview] of previews) if (preview.expires <= Date.now()) previews.delete(key);
				const { items } = await store.plans.all.page({}, 1000, ctx);
				for (const { thing, plan } of items) {
					if (!plan.next || plan.next > Date.now()) continue;
					await navigator.locks.request(`${runtime.value.dataDir}/ictrek.model-sync/${thing}`, async () => {
						const current = await store.read({ thing }, ctx);
						if (!current?.next || current.generation !== plan.generation || current.next > Date.now()) return;
						previews.delete(thing);
						const controller = new AbortController();
						active.set(thing, { person: current.person, controller });
						try {
							const signal = ctx.abortSignal
								? AbortSignal.any([controller.signal, ctx.abortSignal])
								: controller.signal;
							await runtime.value.host.root(
								(root) => synchronize(thing, current, root),
								withAbortSignal(signal, ctx),
							);
						} catch (e) {
							ctx.abortSignal?.throwIfAborted();
							const latest = await store.read({ thing }, ctx);
							if (latest && latest.generation === current.generation)
								await store.save(
									{
										thing,
										plan: {
											...latest,
											last: Date.now(),
											next:
												e instanceof TemporaryFailure && latest.repeat && !latest.digest && !latest.pending
													? Date.now() + period
													: 0,
											status: latest.pending ? "Interrupted write. Review before resuming." : failure(e),
										},
									},
									ctx,
								);
						} finally {
							active.delete(thing);
						}
					});
				}
				await sleep(5000, ctx);
			}
		});
		return {};
	});
});

async function synchronize(thing: ThingId, p: Plan, ctx: Context) {
	if (p.pending) throw new CatalogError("Interrupted write");
	const store = await ctx.get(Store, {});
	const items = await refresh(thing, p, ctx);
	if (p.digest && p.digest !== digest(items)) throw new CatalogError("Directory changed. Preview again.");
	const { config, ref } = await checked(thing, p, ctx);
	const { models, managed, changed, rows } = merge(config, items, p);
	let revision = config.revision;
	if (changed) {
		if (!routesPreserved(config.models, models)) throw new CatalogError("Route change refused");
		if (!ref.replaceConfig) throw new CatalogError("Configure denied");
		await store.save({ thing, plan: { ...p, pending: managed } }, ctx);
		await checked(thing, p, ctx);
		ctx.abortSignal?.throwIfAborted();
		const after = await ref.replaceConfig(
			{ config: { ...config.connection, models, modelOverrides: config.modelOverrides }, revision },
			ctx,
		);
		if (!isDeepStrictEqual(after, { ...config, models, revision: after.revision }) || after.revision === revision)
			throw new CatalogError("Review committed configuration");
		revision = after.revision;
	}
	const verified = await checked(thing, { ...p, revision }, ctx);
	if (!isDeepStrictEqual(verified.config, { ...config, models, revision }))
		throw new CatalogError("Readback mismatch");
	const watch = await verified.ref.models.watch(ctx);
	const listed = new Set<string>(watch.value.rows.map((m) => m.model));
	await watch.stop();
	const visible = models.every((m) => listed.has(String(m.id)));
	const now = Date.now();
	const message = [
		changed ? "Updated" : "No changes",
		`${items.length} discovered`,
		`${managed.length} managed`,
		`${rows.filter((r) => r.action === "Manual").length} manual`,
		`${rows.filter((r) => r.action === "Add" && !r.selected).length} new candidates`,
		`${managed.filter((m) => m.missing >= 2).length} missing twice`,
		`${listed.size} listed`,
		visible ? "verified" : "list pending",
	].join(" · ");
	const { digest: _digest, ...done } = p;
	await store.save(
		{
			thing,
			plan: {
				...done,
				managed,
				revision,
				next: p.repeat && visible ? now + period : 0,
				last: now,
				success: now,
				status: message,
			},
		},
		ctx,
	);
}

async function refresh(thing: ThingId, p: Plan, ctx: Context) {
	for (let attempt = 0; ; attempt++) {
		await checked(thing, p, ctx);
		try {
			return await catalog(p.url, ctx.abortSignal);
		} catch (error) {
			ctx.abortSignal?.throwIfAborted();
			if (!(error instanceof TemporaryFailure) || attempt >= 2) throw error;
			await sleep(500 * 2 ** attempt + Math.floor(Math.random() * 500), ctx);
		}
	}
}
