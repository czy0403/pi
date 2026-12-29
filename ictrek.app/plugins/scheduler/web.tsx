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
type EndpointSummary = {
	id: string;
	origin: string;
	bound: boolean;
	auto: boolean;
	disabled: boolean;
	error?: string;
	count: number;
	last?: number;
};
type Report = {
	mode: string;
	endpoint?: string;
	endpoints?: EndpointSummary[];
	origin?: string;
	bound: boolean;
	auto: boolean;
	allowCloud?: boolean;
	cloudCount?: number;
	localCount?: number;
	overrides: Record<string, Record<string, unknown>>;
	error?: string;
	failure?: string;
	last?: number;
	expires?: string;
	rows: { id: string; name: string }[];
};
function Controls({ held }: { held: Held<typeof Panel, typeof read> }) {
	const action = useAction(held);
	const [kind, choose] = useState("scheduler");
	const [endpoint, setEndpoint] = useState("");
	const [url, address] = useState("");
	const [key, secret] = useState("");
	const [auto, repeat] = useState(false);
	const [status, show] = useState<Report>();
	const [message, setMessage] = useState("");
	const [id, select] = useState("");
	const [fields, edit] = useState("{}");
	function send(task: string, targetEndpoint?: string) {
		const ep = targetEndpoint ?? endpoint;
		const request = JSON.stringify({
			kind,
			endpoint: kind === "compatible" && ep ? ep : undefined,
			action: task,
			url,
			key: task === "bind" ? key : undefined,
			auto,
			id,
			fields,
			mode: task.startsWith("mode:") ? task.slice(5) : undefined,
		});
		secret("");
		action.run(async (ctx) => {
			const result: Report = JSON.parse(await held.plain.manage({ request }, ctx));
			setMessage(result.failure ?? (task === "test" ? "模型测试成功" : "已更新"));
			if (!result.failure) {
				show(result);
				if (kind === "compatible") {
					setEndpoint(result.endpoint ?? (ep === "__new__" ? "__new__" : ""));
				}
				if (!result.rows.some((row) => row.id === id)) {
					select("");
					edit("{}");
				}
			}
		});
	}
	return (
		<Stack gap="small">
			<Text>
				V-Scheduler · 在 VOS 工作台顶栏一键授权，或在下方使用个人 Key。实例内的插件及命令可能读取该凭据。
			</Text>
			<select
				aria-label="Provider"
				disabled={action.pending}
				value={kind}
				onChange={(e) => {
					choose(e.target.value);
					setEndpoint("");
					address("");
					secret("");
					show(undefined);
					select("");
					setMessage("");
				}}
			>
				<option value="scheduler">V-Scheduler</option>
				<option value="compatible">OpenAI compatible</option>
			</select>
			{kind === "compatible" && status?.endpoints && (
				<select
					aria-label="Compatible endpoint"
					disabled={action.pending}
					value={endpoint || "__new__"}
					onChange={(e) => {
						const next = e.target.value;
						setEndpoint(next);
						address("");
						secret("");
						select("");
						edit("{}");
						send("status", next);
					}}
				>
					<option value="__new__">新建兼容端点 / New endpoint</option>
					{status.endpoints.map((ep) => (
						<option key={ep.id} value={ep.id}>
							{ep.origin} ({ep.count})
						</option>
					))}
				</select>
			)}
			<input
				aria-label="Endpoint"
				placeholder={kind === "scheduler" ? "留空使用本机，其他设备填写 HTTPS 地址" : "https://example.com/v1"}
				value={url}
				onChange={(e) => {
					address(e.target.value);
					secret("");
				}}
			/>
			<input
				type="password"
				autoComplete="off"
				aria-label="Personal API Key"
				placeholder="个人 Key"
				value={key}
				onChange={(e) => secret(e.target.value)}
			/>
			{kind === "compatible" && (
				<label>
					<input type="checkbox" checked={auto} onChange={(e) => repeat(e.target.checked)} />每 10 分钟自动同步
				</label>
			)}
			<Button disabled={!key || action.pending} onClick={() => send("bind")}>
				授权并同步 / Connect
			</Button>
			<Button disabled={action.pending} onClick={() => send("status")}>
				查看状态 / Status
			</Button>
			<Text>{message}</Text>
			{status && (
				<>
					<Text>
						{status.origin ?? "未连接"} · {status.mode}
						{kind === "scheduler" && status.bound
							? ` · 本地 ${status.localCount ?? 0} / 云端 ${status.cloudCount ?? 0}${status.allowCloud ? "（云端已启用）" : "（云端默认关闭）"}`
							: ""}{" "}
						· {status.error ?? ""} {status.last ? new Date(status.last).toLocaleString() : ""}{" "}
						{status.expires ? "到期 " + status.expires : ""}
					</Text>
					{["internet", "internal", "isolated"].map((mode) => (
						<Button
							key={mode}
							disabled={action.pending || mode === status.mode}
							onClick={() => {
								if (window.confirm("网络模式变更可能中断任务，继续？")) send("mode:" + mode);
							}}
						>
							{mode}
						</Button>
					))}
					{status.bound && (
						<>
							{kind === "scheduler" && (status.cloudCount ?? 0) > 0 && (
								<Button
									disabled={action.pending}
									onClick={() => {
										if (
											status.allowCloud ||
											window.confirm("启用云端模型后，代码和会话内容可能发送至云端服务。继续？")
										) {
											send("cloud");
										}
									}}
								>
									{status.allowCloud ? "停用云端模型" : `启用云端模型（${status.cloudCount} 个）`}
								</Button>
							)}
							{kind === "compatible" && (
								<Button disabled={action.pending} onClick={() => send("automatic")}>
									{status.auto ? "暂停自动同步" : "开启自动同步"}
								</Button>
							)}
							<Button disabled={action.pending} onClick={() => send("sync")}>
								立即同步 / Refresh
							</Button>
							<select
								aria-label="Model"
								disabled={action.pending}
								value={id}
								onChange={(e) => {
									select(e.target.value);
									edit(JSON.stringify(status.overrides[e.target.value] ?? {}, null, 2));
								}}
							>
								<option value="">选择要测试的模型</option>
								{status.rows.map((m) => (
									<option key={m.id} value={m.id}>
										{m.name}
									</option>
								))}
							</select>
							<Button
								disabled={!id || action.pending}
								onClick={() => {
									if (window.confirm("向所选模型发送测试请求，可能产生费用。继续？")) send("test");
								}}
							>
								测试模型 / Test
							</Button>
							<Text>
								覆盖 name、contextWindow、maxTokens、tools、vision、reasoning 或
								thinkingLevelMap。输入空对象恢复默认。
							</Text>
							<textarea aria-label="Model overrides" value={fields} onChange={(e) => edit(e.target.value)} />
							<Button disabled={!id || action.pending} onClick={() => send("override")}>
								保存参数
							</Button>
							<Button
								disabled={action.pending}
								onClick={() => {
									if (window.confirm("仅移除本地凭据，不撤销服务端 Key。继续？")) send("unbind");
								}}
							>
								移除本地绑定
							</Button>
						</>
					)}
				</>
			)}
		</Stack>
	);
}
