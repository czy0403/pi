// Only the trusted VOS launch pages (LAN and verified remote relay) may embed this instance.
import { contribute, defineFacet } from "@earendil-works/pi-roam/v1";
import { Http } from "@earendil-works/pi-roam/v1/server";

import { framePlugin } from "./plugin.ts";

function resolveFramers(): string[] {
	const fromCsv = (process.env.PLATFORM_ORIGINS ?? "")
		.split(",")
		.map((s) => s.trim())
		.filter((s) => /^https:\/\/[a-z0-9.-]+(?::\d{2,5})?$/i.test(s));
	const platformHost = process.env.PLATFORM_HOST?.trim();
	const primary = platformHost ? `https://${platformHost}` : "https://__VOS_HOST__";
	const out = new Set<string>(fromCsv);
	out.add(primary);
	return [...out];
}

const framers = resolveFramers();
export default defineFacet((host) => {
	contribute(host, framePlugin.id("http"), (self) => {
		self.contribute(Http, { framers });
	});
});
