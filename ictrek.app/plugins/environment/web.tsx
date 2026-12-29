import { Button, Stack, Text } from "@earendil-works/elanor-react";
import { defineFacet, Translations } from "@earendil-works/pi-roam/v1";
import { type Held, SettingsIcon, thingPage, useAction, useHeld, useMe } from "@earendil-works/pi-roam/v1/web";
import { useState } from "react";
import { Kind, messages, Panel } from "./contract.ts";
export default defineFacet((_host, self) => {
	thingPage(self, Kind, {
		title: messages.message("title"),
		icon: SettingsIcon,
		views: [],
		configuration: true,
		settings: { component: Page },
	});
	self.contribute(Translations, messages.translations);
});
const read = [] as const;
function Page() {
	const me = useMe();
	const hold = useHeld(Panel, {}, read);
	return me?.kind === "person" && me.owner && hold.kind === "ready" ? <Controls held={hold.held} /> : null;
}
type Report = {
	os: string;
	arch: string;
	image: string;
	tools: { name: string; version: string; source: string; path: string; active: string; status: string }[];
};
function Controls({ held }: { held: Held<typeof Panel, typeof read> }) {
	const action = useAction(held);
	const [data, set] = useState<Report>();
	return (
		<Stack gap="small">
			<Text>开发环境 · 检测预装工具，不执行用户替换的程序。</Text>
			<Button
				pending={action.pending}
				onClick={() => action.run(async (ctx) => set(JSON.parse(await held.plain.inspect({}, ctx))))}
			>
				检测工具 / Verify
			</Button>
			{data && (
				<>
					<Text>
						{data.os} · {data.arch} · {data.image}
					</Text>
					<a
						download="vi-roam-tools.json"
						href={"data:application/json;charset=utf-8," + encodeURIComponent(JSON.stringify(data, null, 2))}
					>
						导出环境信息 / Export
					</a>
					{data.tools.map((t) => (
						<Text key={t.name}>
							{t.name} {t.version} · {t.source} · {t.path} · {t.status} {t.active !== t.path ? t.active : ""}
						</Text>
					))}
				</>
			)}
		</Stack>
	);
}
