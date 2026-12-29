// Only the trusted VOS launch page may embed this instance.
import { contribute, defineFacet } from "@earendil-works/pi-roam/v1";
import { Http } from "@earendil-works/pi-roam/v1/server";

import { framePlugin } from "./plugin.ts";
const platformHost = process.env.PLATFORM_HOST?.trim();
const framer = platformHost ? `https://${platformHost}` : "https://__VOS_HOST__";
export default defineFacet((host) => {
	contribute(host, framePlugin.id("http"), (self) => {
		self.contribute(Http, { framers: [framer] });
	});
});
