// Only the trusted VOS launch page may embed this instance.
import { contribute, defineFacet } from "@earendil-works/pi-roam/v1";
import { Http } from "@earendil-works/pi-roam/v1/server";

import { framePlugin } from "./plugin.ts";
export default defineFacet((host) => {
	contribute(host, framePlugin.id("http"), (self) => {
		self.contribute(Http, { framers: ["https://__VOS_HOST__"] });
	});
});
