# p0.16 默认远程入口、单标签同站分源与跨设备恢复实机验收

2026-12-30，tc35（ARM64 `arm-cpu`，`device_id=0f44a2`，VOS `1.1.0-20261226.2.g5cf116e6`，Traefik `3.6.10`）。Pi 基线 `9cc4b6b45b`，改动仅位于 `ictrek.app/`，未修改上游 Pi/Chord 源码或依赖锁文件。本地改动未提交、未发布，未推送正式镜像或写入飞书发布表。

## 平台远程入口现状核查

实查 `tc35` 与 `ictrek-monorepo` 源码，确认当前 VOS 远程通道能力如下：

1. **新默认远程入口（`vos-console` relay + 内建服务 `com.ictrek.vos-http`）**：
   - `tc35`（`0f44a2`）已通过 `device_link` 在线连入 `console.ictrek.com`。公网探测 `https://0f44a2.d.ictrek.com/` 与 `https://0f44a2--r-f81f12de.d.ictrek.com/` 均命中公信通配证书 `*.d.ictrek.com`（`ssl=0`，未带 Cookie 返回 `401`）；二级子域 `https://sub.0f44a2.d.ictrek.com/` 超出单层通配证书范围（`ssl=18`）。
   - `vos-console` `DeviceGateway` + `ServiceHttpProxy` 已将任意根路径与 WebSocket `Upgrade` 经 yamux 转发至设备 Traefik `web-internal`（`:1182` 明文 HTTP），**保留浏览器原始 `Host` 头**并注入 `X-VOS-Device-Id: 0f44a2`。
   - 阿里云 Traefik（`HostRegexp('^[a-z0-9][a-z0-9-]{0,63}\.d\.ictrek\.com$')`）、DNS `*.d.ictrek.com`、TLS SAN `*.d.ictrek.com` 与父域 Cookie `vos_device_session`（`Domain=.ictrek.com`、`HttpOnly`、`SameSite=Lax`、`Secure`）均已覆盖单标签子源。
   - **唯一平台侧缺口**：`components/vos-console/backend/src/device/gateway.rs` 的 `DeviceGateway::parse_host_value` 目前将 `.d.ictrek.com` 前的整个单标签视作 `device_id`，尚未支持剥离 `--<sub-origin>` 后缀（如 `0f44a2--r-<8hex>.d.ictrek.com` / `0f44a2--p-<8hex>.d.ictrek.com`）。
2. **旧 `frpc` 路径隧道（`https://d.ictrek.com/0f44a2/`）**：固定单域名与 `/0f44a2` 前缀，设备 `nas.yml` 去前缀并将 `Host` 覆写为 `127.0.0.1`，无法提供每实例分源隔离。

## 升级与构建记录

- tc35 从 `0.1.0-p0.15.2` 经正常 VOS `upgrade_async` 依次升级至 `0.1.0-p0.16`、`0.1.0-p0.16.1`、`0.1.0-p0.16.2`、`0.1.0-p0.16.3`、`0.1.0-p0.16.4` 与 `0.1.0-p0.16.5`（无卸载、无清卷、无强制升级）。最终任务 `vos_platform-app_store_install-01MB1BK6BPBPN2WPHTBXNRFNXH` 为 `Completed`，应用状态 `installed`。
- 最终镜像：`vi-roam-gateway:0.1.0-p0.16.5`（`62c96ca0921f`）、`vi-roam:0.1.0-p0.16`（`ec86521fd6f4`，23 项 `tools verify` 全部通过，内置更新版 `vos-frame`）。候选包 `vi-roam_0.1.0-p0.16.5_pull.tar` SHA-256 为 `4cd424ec3aa61e04c4ebec02834a9e54e08a674869f7024ec45fd79c63a8f723`，内置 `scripts/check_offline.py` 与双 Compose 校验通过。
- 实机联调与真实浏览器验证期间发现并修复四处关键细节：
  1. **明文 HTTP 入口覆写 `X-Forwarded-Proto`（`0.1.0-p0.16.1` / `0.1.0-p0.16.2`）**：VOS Traefik `web-internal`（`:1182`）未配置 `forwardedHeaders.trustedIPs`，会将 `vos-console` 注入的 `X-Forwarded-Proto: https` 覆写为 `http`（且 `X-Forwarded-Port` 随无端口 `Host` 变为 `80`），但完整保留 `X-VOS-Device-Id`。在 `p0/gateway/remote.go` 的 `hasTrustedRelayHeaders` 中按精确 `X-VOS-Device-Id` + `X-Forwarded-Proto`（`https`/`http`）判定，同时所有写接口与浏览器 API 仍强制校验严格 `https://` `Origin` 与受信任远程域名白名单。
  2. **WebSocket `Upgrade` 覆写 `X-Forwarded-Proto: ws`（`0.1.0-p0.16.3`）**：Traefik v3.6.10 在转发 `Upgrade: websocket` 时将 `X-Forwarded-Proto` 设为 `ws`（原校验返回 `421`）。改为在存在 `Upgrade` 头时放行 `ws`/`wss`（非升级请求仍拒绝 `ws`），修复后 `/chord` WebSocket 握手与重连均返回真实 `HTTP/1.1 101 Switching Protocols`。
  3. **局域网与远程门户信任边界物理分离（`0.1.0-p0.16.4`）**：将 `vi-roam`（`:8080`）固定至 `entrypoints=web`（`:1180` 局域网），绝不信任任何 `X-VOS-Device-Id` 远程中继头；新增仅挂 `entrypoints=web-internal`（`:1182`）的 `vi-roam-remote-portal`（`:8082`）承接远程/内部门户流量，彻底防止局域网客户端伪造中继头触发远程门户分支。
  4. **真实浏览器远程子源 CSP 改写与去重（`0.1.0-p0.16.5`）**：真实 Chrome `159.0.8154.113` 实测发现，Pi Roam 响应 CSP 含 `script-src https://<targetHost>/_chord/web/ ...` 与 `connect-src 'self' wss://<targetHost>`；仅改写 `frame-ancestors` 会导致真实浏览器拦截全部 `/_chord/web/*.js` 脚本并白屏，且代理前预置的兜底 `Content-Security-Policy` 会与 `ReverseProxy` 叠加产生重复头。新增 `rewriteInstanceCSP` 按 CSP token 边界将 `https://<targetHost>` 与 `wss://<targetHost>` 改写为当前已验签远程子源（不放宽任何 nonce、hash 或 `'none'`/`'self'` 策略），并在代理前清理预置兜底头。

## 核心改动

- **双入口平台源识别与单标签同站分源（`p0/gateway/remote.go`、`main.go`、`store.go`）**：
  - 支持同时从局域网 `PLATFORM_HOST`（`https://192.168.1.35:1180`）与可信 VOS 远程平台源（`https://<REMOTE_DEVICE_ID>.<domain>`，默认白名单 `d.ictrek.com,d.vivibit.com,d.cd220.ictrek.internal`）访问入口页、管理页、V-Scheduler、外部目录、预览与协作接口。
  - 按请求来源动态下发局域网 `.local:1180` 或远程单标签同站分源：工作台 `<device-id>--r-<sub8>.<domain>`、独立预览 `<device-id>--p-<sub8>.<domain>`，均映射至同一后台用户实例（`vr-<sub24>`），租约与 Cookie 严格绑定实际外部主机（局域网与远程互不通用）。
  - Gateway 物理分离三路入口：`:8080`（`vi-roam`，仅 `web` `:1180` 局域网门户，拒绝远程中继头）、`:8082`（`vi-roam-remote-portal`，仅 `web-internal` `:1182` 远程/内部门户）与 `:8081`（`vi-roam-remote-work`，仅 `web-internal` `:1182` 远程工作台/预览子源，均不暴露宿主机端口）。转发至 Pi Roam 时将已验签的外部 `Origin`/`Host`/`Referer` 重写为实例 `--public-host`，剥离全部入站 `Cookie`（含 `vos_device_session`）与出站 `Set-Cookie`，并按 token 边界将响应 CSP 的实例自身源（`https://<targetHost>`、`wss://<targetHost>`）改写为当前远程子源、将 `frame-ancestors` 收敛为当前已验证的父级 VOS 源（保留其余全部上游 CSP 策略且无重复头）。
- **入口页、预览、协作与 `vos-frame` 适配（`index.html`、`preview.go`、`collab.go`、`admin.go`、`provisioner/main.go`、`plugins/vos-frame/server.ts`、`src/docker-compose.yml`、`scripts/package.sh`）**：
  - 远程 `/_pilot/reachable` 采用 `credentials: "include"` 与精确 `Access-Control-Allow-Origin` + `Access-Control-Allow-Credentials: true`，以携带同站父域 `vos_device_session` 通过 `vos-console` 网关；局域网继续保持 `credentials: "omit"`。
  - `previewLaunchHTML` 与 `collabLaunchHTML` 增加 `window.vos_platform` 异步注入等待；`plugins/vos-frame/server.ts` 与 `provisioner` 支持 `PLATFORM_ORIGINS` 多可信嵌入源。
  - `scripts/package.sh` 支持 `REMOTE_DEVICE_ID`（默认读取 `/etc/vos/device-id`）与 `REMOTE_DOMAINS`，并在打包校验中检查无残留占位符与 `vi-roam-remote-work` 路由标签。

## 单元测试与实机验收

- **单测与静态校验**：`p0/discovery`（1/1）、`p0/egress`（4/4）、`p0/provisioner`（3/3，含 `PLATFORM_ORIGINS` 校验）、`p0/gateway`（23/23，含 `p016_test.go` 全部 4 组双入口/远程子源/跨面隔离/预览与管理单测）全部通过 `go vet` 与 `go test -race`；`p0/instance/bridge.mjs` 与 `catalog.test.mjs`（4/4）通过；`scripts/package.sh` 与 `scripts/check_offline.py` 通过。
- **Traefik 路由实查**：tc35 实时路由确认 `vi-roam@docker` 仅挂 `web`（`:1180` → `:8080`），`vi-roam-remote-portal@docker` 仅挂 `web-internal`（`:1182` → `:8082`），`vi-roam-remote-work@docker` 仅挂 `web-internal`（`prio=500`，`HostRegexp('^0f44a2--(r|p)-[a-f0-9]{8}\.d\..+$')` → `:8081`），`vi-roam-work@docker` 继续挂在 `web`（`:1180` → `:8443`）。
- **真实双浏览器（Chrome `159.0.8154.113` 两份独立配置）+ 真实 V-Scheduler 本地模型跨设备恢复与续聊实测**：
  - **设备 1（局域网 Chrome 159 Profile A）**：访问 `https://192.168.1.35:1180` 登录 VOS 并进入 `https://m112-roam.local:1180` 嵌入工作台，默认选中真实本地模型 `v-scheduler/ollama-qa/qwen3.5:2b`；创建真实 Pi 会话 `01a2c2c2-8af4-71a5-a185-c5519cee66c0`，在 `/home/node/work/p016-real-agent`（初始 `calc.mjs` SHA-256 `2d9787e453c0...`，基线 `node --test` 失败）下达真实代码修复与 `sleep 8 && node --test` 指令；任务执行中途（`runs.log=0`）点击「退出工作台」并关闭设备 1 标签页。
  - **设备 2（远程 Chrome 159 Profile B，零共享 Cookie/存储）**：经强制校验父域 `vos_device_session`（`Domain=.ictrek.com; HttpOnly; SameSite=Lax; Secure`）的本机 TLS 模拟中继直连 tc35 Traefik `:1182`。未登录态直访 `https://0f44a2--r-f81f12de.d.ictrek.com/` 被中继返回 `401`；登录后经 `https://0f44a2.d.ictrek.com` 打开 Vi Roam，完整走通 `index.html` 远程 `credentials: "include"` 探测、`/_pilot/start`、`/sw.js` Service Worker（`scope: https://0f44a2--r-f81f12de.d.ictrek.com/`，`active: activated`）与真实 `wss://0f44a2--r-f81f12de.d.ictrek.com/chord`（`101`），零 CSP 报错。
  - **接管结果与防重放**：设备 2 打开同一会话 `01a2c2c2-8af4-71a5-a185-c5519cee66c0`，等到任务 1 在后台完成：`calc.mjs` 已修复为 `return a * b;`，`runs.log` 记录 `total=1 / PASS=1`；主动刷新远程页面后仍为 `1`（零重复执行）。
  - **远程续聊验证上下文保留**：设备 2 在同一会话续发第二轮编码指令（新增 `subtract(a, b)` 与对应单测并回顾第一轮修复），模型准确回忆此前 `multiply` 从 `+` 改为 `*` 的修复并完成改动，独立执行 `node --test` 返回 `tests 2 / pass 2 / fail 0`。
- **所有者双入口回归与真实 `/chord` WebSocket**：
  - 局域网入口（`https://192.168.1.35:1180` → `m112-roam.local:1180`）：`is_remote=false`、`/_pilot/reachable` `204`、`/_pilot/start` `303`、`/_chord/web/base` `200`、`/sw.js` `200`、V-Scheduler `bound=True`、`~/work/vi-roam-p013-j2w` 保留。
  - 远程中继入口（经 Traefik `:1182`，携带 `vos-console` 同款头 `Host: 0f44a2.d.ictrek.com` + `X-VOS-Device-Id: 0f44a2`）：入口页 `200` 且 CSP 含 `https://*.d.ictrek.com`；`exchange` 返回 `is_remote=true` 与 `0f44a2--r-f81f12de.d.ictrek.com`；`/_pilot/reachable` `204`（带 `ACAO` + `ACAC: true`）；`/_pilot/start` `303` + `__Host-roamPilot-*` Cookie；兑换真实 Pi 片段令牌后 `/_pi-roam/signed-in` `200`、`/_chord/web/base` `200`（单份重写 CSP、`frame-ancestors https://0f44a2.d.ictrek.com`、无 `Set-Cookie`）、`/sw.js` `200`；真实 `/chord` WebSocket 首次握手与断线重连均返回 **`HTTP/1.1 101 Switching Protocols`**。
- **跨面、多用户、预览与管理页远程隔离**：
  - 局域网 `:1180`（`:8080`）伪造 `Host: 0f44a2.d.ictrek.com` + `Origin: https://0f44a2.d.ictrek.com` + `X-VOS-Device-Id: 0f44a2` 直接返回 `403`；远程 Cookie 复用至局域网主机返回 `401`；缺失/伪造 `X-VOS-Device-Id` 与 `http://` 非加密 `Origin` 均返回 `403`/`421`。
  - 临时普通账号 `vi_roam_p016_b` 经远程入口按需分配独立实例与独立远程源 `0f44a2--r-<sub8>.d.ictrek.com`；跨用户提交远程票据返回 `403`，跨用户复用远程 Cookie 返回 `401`。
  - 远程独立预览（`0f44a2--p-f81f12de.d.ictrek.com`）创建、分享给 `vi_roam_p016_b`（`200`）、工作台 Cookie 越权访问拒绝（`401`）与撤权即时失效（`401`）全部通过。
  - 远程管理页（`0f44a2.d.ictrek.com/app/com.ictrek.vi-roam/admin/*`）：管理员返回 `200`，普通账号返回 `403`。
- **清理核验**：临时账号 `vi_roam_p016_b`、临时子项目、临时卷、临时预览、临时 Chrome 配置与 `/home/node/work/p016-real-agent` 已全部清理；tc35 仅保留原有 `vr-f81f12de873d156ef0c20039-roam-1`（`vi-roam:0.1.0-p0.16`，`healthy`，`~/work/vi-roam-p013-j2w` 完好）及 `0.1.0-p0.16.5` 网关套件。

## 待平台侧协同与未验证项

- **待平台侧 `vos-console` 放开单标签子源解析（已提交 [ictrektech/ictrek-monorepo#12](https://github.com/ictrektech/ictrek-monorepo/issues/12)）**：
  - 本轮已在真实 Chrome 159 下经模拟 `vos-console` 父域 Cookie + TLS 中继直连 tc35 Traefik `:1182` 验证了完整浏览器渲染、Service Worker、`/chord` WebSocket 与真实 V-Scheduler 本地模型跨设备恢复续聊。
  - 待 `DeviceGateway::parse_host_value` 上线支持 `<device-id>--<slot>.d.<domain>` 后，仅需经真实公网 `https://0f44a2.d.ictrek.com` → `https://0f44a2--r-f81f12de.d.ictrek.com` 做一次公网冒烟复验（Vi Roam 侧无需改代码）。
- WebKit / 移动端浏览器、`amd-cpu`（`tc201`）与 `tc207` 多架构安装、含忙碌实例的升级与失败恢复、正式发布流水线与中英文用户文档留待 `P4`。
