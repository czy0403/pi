import { defineFacet } from "@earendil-works/pi-roam/v1";
import { admitOwner, thingServer } from "@earendil-works/pi-roam/v1/server";
import { Kind, Panel } from "./contract.ts";
import { execFile } from "node:child_process";
export default defineFacet((host) => {
	thingServer(host, Kind, { implement: () => ({}) });
	host.serve(
		Panel,
		() => ({
			inspect: async () =>
				new Promise<string>((resolve, reject) =>
					execFile("/usr/local/bin/tools", ["export"], { timeout: 30000 }, (err, stdout) =>
						err ? reject(Error("Tool check failed")) : resolve(stdout),
					),
				),
		}),
		{ admit: admitOwner },
	);
});
