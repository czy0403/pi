import {
	admin,
	arr,
	bool,
	editor,
	method,
	obj,
	opt,
	Server,
	type Static,
	str,
	ThingId,
} from "@earendil-works/pi-roam/v1";

import { sync } from "./plugin.ts";
export { sync };
export const messages = sync.messages({
	en: { title: "Model sync" },
	"zh-Hans": { title: "模型同步" },
});
export const SettingsKind = sync.thing("settings", {
	version: 1,
	placeAtLeast: { people: editor, agents: admin },
	seed: { name: "Model sync", input: {} },
	input: obj({}),
	ticks: { view: { label: messages.message("title"), atLeast: admin, for: "people", gives: [] } },
});
const Endpoint = obj({ thing: ThingId, name: str(), summary: str(), allowed: bool(), status: str(), bound: bool() });
export type Endpoint = Static<typeof Endpoint>;
const Report = obj({
	message: str(),
	token: opt(str()),
	rows: arr(obj({ id: str(), action: str(), hint: str(), detail: str(), available: bool(), selected: bool() })),
});
export type Report = Static<typeof Report>;
export const Panel = sync.remote("panel", {
	version: 1,
	params: {},
	hostAddress: () => Server(),
	admission: obj({}),
	state: {},
	methods: {
		list: method(obj({}), arr(Endpoint)),
		preview: method(obj({ thing: ThingId }), Report),
		approve: method(
			obj({ thing: ThingId, token: str(), selected: arr(str(), { max: 2000 }), repeat: bool() }),
			Report,
		),
		control: method(obj({ thing: ThingId, action: str() }), Report),
	},
});
