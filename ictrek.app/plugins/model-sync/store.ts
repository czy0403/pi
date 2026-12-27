// A row contains only the allowed metadata and schedule, never the provider config.
import {
	arr,
	bool,
	evolveTable,
	type FacetHost,
	int,
	json,
	map,
	method,
	nullable,
	obj,
	opt,
	PersonId,
	type PiRoamPrincipal,
	queries,
	query,
	type Schema,
	type Static,
	str,
	ThingId,
	WorkspaceId,
} from "@earendil-works/pi-roam/v1";
import { sync } from "./contract.ts";

const fields = {
	id: str(),
	name: str(),
	input: arr(str()),
	reasoning: opt(bool()),
	contextWindow: opt(int()),
	maxTokens: opt(int()),
};
function planSchema<T>(model: Schema<T>) {
	const Managed = arr(obj({ model, missing: int(), manual: arr(str()) }));
	return obj({
		workspace: WorkspaceId,
		person: PersonId,
		url: str(),
		revision: str(),
		selected: arr(str()),
		managed: Managed,
		next: int(),
		last: int(),
		success: int(),
		status: str(),
		repeat: bool(),
		generation: str(),
		digest: opt(str()),
		pending: opt(Managed),
	});
}
export const PlanV1 = planSchema(obj(fields));
const Plan = planSchema(obj({ ...fields, thinkingLevelMap: opt(map(nullable(str()))) }));
export type Plan = Static<typeof Plan>;
export const RowsV1 = sync.table("plans", {
	version: 1,
	columns: { thing: ThingId, plan: json(PlanV1, { version: 1 }) },
	key: ["thing"],
});
// Existing plans have no baseline for levels. The first merge protects maps already present in native settings.
const Rows = evolveTable(RowsV1, (t) =>
	t.json("plan", json(Plan, { version: 2, migrate: (old) => old as Static<typeof PlanV1> })),
);
export const Store = sync.local("store", {
	version: 2,
	params: {},
	members: {
		plans: queries(obj({ thing: ThingId, plan: Plan }), { all: obj({}) }),
		read: method(obj({ thing: ThingId }), nullable(Plan)),
		save: method(obj({ thing: ThingId, plan: nullable(Plan) })),
	},
});
export function serveStore(host: FacetHost<PiRoamPrincipal>) {
	host.serve(Store, (_, self) => {
		const rows = self.table(Rows);
		return {
			plans: self.queries(
				rows,
				{ map: ({ thing, plan }) => ({ thing, plan }) },
				{ all: (_: Record<never, never>) => query(Rows) },
			),
			read: ({ thing }, ctx) => self.tx(async (tx) => (await tx.get(rows, { thing }))?.plan ?? null, ctx),
			save: ({ thing, plan }, ctx) =>
				self.tx(async (tx) => {
					if (plan) tx.put(rows, { thing, plan });
					else tx.delete(rows, { thing });
					return null;
				}, ctx),
		};
	});
}
