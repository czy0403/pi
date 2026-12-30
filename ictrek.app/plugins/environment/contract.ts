import { admin, editor, method, obj, Server, str } from "@earendil-works/pi-roam/v1";
import { app } from "./plugin.ts";
export const messages = app.messages({
	en: { title: "Development environment" },
	"zh-Hans": { title: "开发环境" },
});
export const Kind = app.thing("settings", {
	version: 1,
	placeAtLeast: { people: editor, agents: admin },
	seed: { name: "Development environment", input: {} },
	input: obj({}),
	ticks: { view: { label: messages.message("title"), atLeast: admin, for: "people", gives: [] } },
});
export const Panel = app.remote("panel", {
	version: 1,
	params: {},
	hostAddress: () => Server(),
	admission: obj({}),
	state: {},
	methods: { inspect: method(obj({}), str()) },
});
