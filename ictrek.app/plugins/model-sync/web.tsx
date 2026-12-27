import { Button, Stack, Text } from "@earendil-works/elanor-react";
import { defineFacet, Translations } from "@earendil-works/pi-roam/v1";
import {
	ErrorLine,
	type Held,
	SettingsIcon,
	thingPage,
	useAction,
	useHeld,
	useMe,
} from "@earendil-works/pi-roam/v1/web";
import { useState } from "react";
import { type Endpoint, messages, Panel, type Report, SettingsKind } from "./contract.ts";

export default defineFacet((_host, self) => {
	thingPage(self, SettingsKind, {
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

function Controls({ held }: { held: Held<typeof Panel, typeof read> }) {
	const [items, setItems] = useState<Endpoint[]>();
	const action = useAction(held);
	return (
		<Stack gap="small">
			<Text>Local Magpie · Anonymous GET /models only. No inference or sign-in changes.</Text>
			<Button
				pending={action.pending}
				onClick={() => action.run(async (ctx) => setItems(await held.plain.list({}, ctx)))}
			>
				Check endpoints
			</Button>
			<ErrorLine text={action.error} />
			{items?.length === 0 && <Text>No global compatible endpoints</Text>}
			{items?.map((e) => (
				<EndpointPanel key={e.thing} endpoint={e} held={held} />
			))}
		</Stack>
	);
}

function EndpointPanel({ held, endpoint: e }: { held: Held<typeof Panel, typeof read>; endpoint: Endpoint }) {
	const { thing } = e;
	const [result, setResult] = useState<Report>();
	const [selected, select] = useState<string[]>([]);
	const [repeat, setRepeat] = useState(false);
	const [confirmed, confirm] = useState(false);
	const action = useAction(held);
	const token = result?.token;
	return (
		<Stack gap="small">
			<div data-sync="endpoint">
				<strong>{e.name}</strong>
				<p>{e.summary}</p>
				{e.status}
			</div>
			{e.allowed ? (
				<Button
					pending={action.pending}
					onClick={() =>
						action.run(async (ctx) => {
							const preview = await held.plain.preview({ thing }, ctx);
							setResult(preview);
							select(preview.rows.filter((r) => r.selected).map((r) => r.id));
							confirm(false);
							setRepeat(false);
						})
					}
				>
					Preview public catalog
				</Button>
			) : (
				<Text>Blocked. Check the address, API, source and login.</Text>
			)}
			{e.bound &&
				["Sync now", "Pause", "Unbind"].map((label) => (
					<Button
						key={label}
						pending={action.pending}
						onClick={() =>
							action.run(async (ctx) => setResult(await held.plain.control({ thing, action: label }, ctx)))
						}
					>
						{label}
					</Button>
				))}
			<ErrorLine text={action.error} />
			{result && <div data-sync="result">{result.message}</div>}
			{token && (
				<>
					<Text>
						Dynamic routes can change backends. Check individual IDs to allow them. Prices and tool support are
						informational.
					</Text>
					{result.rows.map((r) => (
						<div
							key={r.id}
							data-sync="row"
							style={{ borderTop: "1px solid currentColor", paddingBlock: 8, overflowWrap: "anywhere" }}
						>
							<label htmlFor={`${thing}-${r.id}`}>
								{r.available && (
									<input
										id={`${thing}-${r.id}`}
										type="checkbox"
										checked={selected.includes(r.id)}
										onChange={(event) =>
											select(
												event.target.checked ? [...selected, r.id] : selected.filter((id) => id !== r.id),
											)
										}
									/>
								)}{" "}
								<strong>{r.id}</strong> · {r.action}
							</label>
							<div>{r.detail}</div>
							<small>{r.hint}</small>
						</div>
					))}
					<label>
						<input type="checkbox" checked={confirmed} onChange={(event) => confirm(event.target.checked)} /> This
						endpoint uses standard forms only. Replace the configuration with the merged model list. Hidden JSON
						extensions could be lost.
					</label>
					<label>
						<input type="checkbox" checked={repeat} onChange={(event) => setRepeat(event.target.checked)} />{" "}
						Automatically update selected IDs every 6 hours
					</label>
					<Button
						disabled={!confirmed || !selected.length}
						pending={action.pending}
						onClick={() =>
							action.run(async (ctx) =>
								setResult(await held.plain.approve({ thing, token, selected, repeat }, ctx)),
							)
						}
					>
						Apply selected ({selected.length})
					</Button>
				</>
			)}
		</Stack>
	);
}
