// Reopen a real v1 database before adding effort baselines to its existing plan.
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
	BACKGROUND_CONTEXT as context,
	createHost,
	defineFacet,
	type Facet,
	type Host,
	method,
	obj,
	openStore,
	type PiRoamPrincipal,
	Server,
	sqliteBackend,
	ThingId,
} from "@earendil-works/pi-roam/v1";
import { callerKey, openNodeSqliteDatabase } from "@earendil-works/pi-roam/v1/server";
import { ids } from "@earendil-works/pi-roam/v1/testing";
import { sync } from "../plugin.ts";
import { PlanV1, RowsV1, Store, serveStore } from "../store.ts";

const Old = sync.local("store", {
	version: 1,
	params: {},
	members: { put: method(obj({ thing: ThingId, plan: PlanV1 })) },
});
const oldFacet = defineFacet((host) => {
	host.serve(Old, (_, self) => {
		const rows = self.table(RowsV1);
		return {
			put: (row, ctx) =>
				self.tx(async (tx) => {
					tx.put(rows, row);
					return null;
				}, ctx),
		};
	});
});

test("preserves bindings, selection and pending intents from v1", async (t) => {
	const dir = await mkdtemp(join(tmpdir(), "model-sync-"));
	t.after(() => rm(dir, { recursive: true, force: true }));
	const path = join(dir, "store.db");
	const thing = ids.thing("endpoint");
	const model = { id: "group/kimi-flash", name: "Kimi", input: ["text"], reasoning: true };
	const managed = [{ model, missing: 0, manual: ["name"] }];
	const plan = {
		person: ids.person("owner"),
		workspace: ids.workspace("global"),
		url: "local",
		revision: "a",
		generation: "b",
		selected: [model.id],
		managed,
		pending: managed,
		last: 1,
		success: 1,
		next: 2,
		status: "Updated",
		repeat: true,
	};
	await on(path, oldFacet, async (host) => {
		await (await host.get(Old, {}, context)).put({ thing, plan }, context);
	});
	await on(
		path,
		defineFacet((host) => serveStore(host)),
		async (host) => {
			const store = await host.get(Store, {}, context);
			assert.deepEqual(await store.read({ thing }, context), plan);
			const updated = { ...model, thinkingLevelMap: { off: null, high: "high" } };
			await store.save({ thing, plan: { ...plan, managed: [{ ...managed[0], model: updated }] } }, context);
			assert.deepEqual((await store.read({ thing }, context))?.managed[0].model, updated);
		},
	);
});

async function on(path: string, facet: Facet<PiRoamPrincipal>, work: (host: Host<PiRoamPrincipal>) => Promise<void>) {
	const store = await openStore(sqliteBackend(await openNodeSqliteDatabase(path)), context);
	const host = createHost<PiRoamPrincipal>({
		address: Server(),
		principal: { kind: "server" },
		principalKey: callerKey,
		store,
		onError: (error) => assert.fail(error.kind),
	});
	try {
		await host.load([{ name: sync.name, facet }], context);
		await work(host);
	} finally {
		await host.close(context);
		await store.close(context);
	}
}
