// A row contains only the allowed metadata and schedule, never the provider config.
import {
	arr,
	bool,
	type FacetHost,
	int,
	json,
	method,
	nullable,
	obj,
	opt,
	PersonId,
	type PiRoamPrincipal,
	queries,
	query,
	type Static,
	str,
	ThingId,
	WorkspaceId,
} from "@earendil-works/pi-roam/v1";
import { sync } from "./contract.ts";

const Model = obj({
	id: str(),
	name: str(),
	input: arr(str()),
	reasoning: opt(bool()),
	contextWindow: opt(int()),
	maxTokens: opt(int()),
});
const Managed = arr(obj({ model: Model, missing: int(), manual: arr(str()) }));
const Plan = obj({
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
export type Plan = Static<typeof Plan>;
const Rows = sync.table("plans", {
	version: 1,
	columns: { thing: ThingId, plan: json(Plan, { version: 1 }) },
	key: ["thing"],
});
export const Store = sync.local("store", {
	version: 1,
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
