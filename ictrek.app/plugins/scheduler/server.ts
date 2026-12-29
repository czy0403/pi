import { defineFacet } from "@earendil-works/pi-roam/v1";
import { admitOwner, thingServer } from "@earendil-works/pi-roam/v1/server";
import { Kind, Panel } from "./contract.ts";
import http from "node:http";
export default defineFacet((host) => {
	thingServer(host, Kind, { implement: () => ({}) });
	host.serve(
		Panel,
		() => ({
			manage: async ({ request }) =>
				new Promise<string>((resolve, reject) => {
					const fail = () => reject(Error("Vi Roam connection unavailable"));
					const req = http.request(
						{ socketPath: "/tmp/vi-roam-settings.sock", path: "/settings", method: "POST", timeout: 90000 },
						(res) => {
							let body = "";
							res.on("data", (chunk) => (body += chunk));
							res.on("end", () => resolve(body));
							res.on("error", fail);
						},
					);
					req.on("error", fail);
					req.on("timeout", () => req.destroy());
					req.end(request);
				}),
		}),
		{ admit: admitOwner },
	);
});
