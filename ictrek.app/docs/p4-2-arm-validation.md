# P4.1 / P4.2 通用多架构包与 tc207（ARM64）实机升级验收

2026-12-30 CST，tc207（Linux ARM64 `arm-cpu`，Jetson Orin NX 16 GB，宿主名 `E1001NX-0F43C4`，`device_id=0f43c5`，`192.168.1.207`，VOS `1.1.0-20261226.2.g5cf116e6`，Traefik `3.6.10`，V-Scheduler `0.1.51` 已安装并运行）。Pi 基线 `7e2a4fe15d`（干净 `main`，领先 `origin/main` 8 个提交），本次仅执行单向同步与实机升级验收，未修改上游 Pi 源码或依赖锁文件，未提交/推送代码、未推送镜像或写入飞书发布表。

## ARM64 构建与离线运行时校验

- **Go / Python 单测**（`tc207`，`go version go1.26.8 linux/arm64`）：`p0/gateway/test_verify_gateway.py`（10/10）、`p0/discovery`（3/3）、`p0/egress`（5/5）、`p0/provisioner`（4/4）、`p0/gateway`（26/26，含 `universal_test.go`）全部通过 `go vet` 与 `go test -count=1 -race`。
- **Gateway 镜像（`linux/arm64`，`FROM scratch`）**：
  - `vi-roam-gateway:0.1.0-p4.2`（复标 `0.1.0-p4.3`），ID `sha256:527b9737ca2397f950eab711f9afed62dffecc5253ef585ad1571be8c4cf14e4`，`38,400,656` 字节。
  - `build-gateway.sh --arch arm64` 与 `verify-gateway.py` 校验 `/gateway`、`/mdns`、`/egress`、`/provisioner` 全部为静态 ELF64、可执行且通过 `FROM scratch` 启动冒烟。
- **个人实例镜像（`linux/arm64`，精简运行版）**：
  - `vi-roam-tools:bookworm-slim`（ID `sha256:bf052e805f60ec716a55eb377360f831aa5cf515f3b48fdf456ec469c849a3f6`）复用缓存层。
  - `vi-roam:0.1.0-p4.2`（复标 `0.1.0-p4.3`），ID `sha256:ef0bd8b2a482f52aaefde14fbd8efe0a4aee3f4e3aa9f37e6f38d16055300971`，`972,106,001` 字节（`/opt/pi` 占用 `193,434,356` 字节，Pi Roam `1.12.0`）。
  - 离线 `--network none` 运行 `verify-runtime.sh` 通过：`tools verify` 23/23 通过（`/opt/vi-tools/tools.lock.json`），Pi Roam 守护进程正常运行，`/bridge/run/control` `POST /login` 返回 `true`。
- **通用多架构 pull 候选包**（`REQUIRE_DOCKER_CONFIG=1`，`--verify-local-gateway arm64`）：
  - `vi-roam_0.1.0-p4.2_pull.tar`：SHA-256 `98508cdc073fbbcca41f24bfc71cf94d4442e86ae5097b51fb51f69c69d74d54`
  - `vi-roam_0.1.0-p4.3_pull.tar`：SHA-256 `40864b47dec7b3cf48bb28ad59c520d1668967be32c182c8cd51c27bbae3646d`

## 顺序升级（`0.1.0-p0.101` → `0.1.0-p4.2`）、跨模板迁移与自动发现

- **升级前基线**：`installed_app_id=01MB2W33V5Q6KG7TFEQ1WZNJCJ`，版本 `0.1.0-p0.101`，Profile `arm-cpu`；已有个人实例 `vr-f81f12de873d156ef0c20039-roam-1`（容器 `bf7244288f90`，`vi-roam:0.1.0-p0.100`，`healthy`，旧模板 `vi-roam-instance`，旧 `ROAM_HOST=tc207-roam.local:1180`），持久文件 `/home/node/work/tc207-e2e-20261230/result.txt` 为 `tc207-roam-e2e-ok`。
- **上传与 Caps 预检**：
  - `POST /v1000/app-store/upload_app` 上传 `0.1.0-p4.2` 返回 `#local:01MB37GZHKWZGGVA2Z8GK1E5S5`。
  - `POST /v1000/app-store/catalog/app_detail` 实测 `arm-cpu` 为 `caps_compatible=true`（`prefer_caps={arch: arm64}`），`amd-cpu` 为 `caps_compatible=false`（`conflicts=['arm-cpu']`）。
- **零配置升级（`0.1.0-p0.101` → `0.1.0-p4.2`）**：
  - `POST /v1000/app-store/upgrade_async`（`profiles: ["arm-cpu"]`，`user_configs: {}`），任务 `vos_platform-app_store_install-01MB37H7PY42MMM8NJYHM6558J` `Completed`；`installed_app_id=01MB37H7PDXR22QMEPDQEVJD7B`，`state=installed`，`runtime_ready=true`，`last_error=null`。
  - 四个 `*-arm` 服务（`gateway-arm`、`provisioner-arm`、`egress-arm`、`discovery-arm`）全部以 0 重启运行：
    - `discovery-arm` 自动发现物理网卡并发布：`publishing vr-0f43c5-roam.local. (+ per-user slugs) on enP1p1s0 (192.168.1.207)`，并向 `/meta/host-lan-ips` 写入 `192.168.1.207`。
    - `gateway-arm` 自动读取 `/etc/vos/device-id`：`gateway started (host=vr-0f43c5-roam.local:1180 remote_device=0f43c5)`。
    - `egress-arm` 自动挂载已有实例目录：`/instances/vr-f81f12de873d156ef0c20039/run (limit=3 selected=internet ssh_restricted=false)`。
- **跨模板升级与自愈观察**：
  - 主应用升级时 `vos-platform-backend:1.1.0-20261226.2.g5cf116e6` 的 `Activities::compose_down` 兜底清理仍误删了旧实例容器 `bf7244288f90`（日志：`docker_cleanup: 兜底清理: 删除残留容器（docker rm -f）成功 project=vos-app-com-ictrek-vi-roam-01mb2w33wtnm163c436rq5ahrc container_id=bf7244288f90`、`inspected=50 removed=1`），持久卷 `vr-f81f12de873d156ef0c20039_home` 完好保留。
  - 由于模板由 `vi-roam-instance` 更名为 `vi-roam-instance-arm`，`/v1000/app/projects/list` 仍记录旧 `project_name="vi-roam-instance"`、`state="deployed"`，平台侧未在升级后自动拉起容器。
  - 管理员通过真实 VOS OAuth2 PKCE 调用 `POST /app/com.ictrek.vi-roam/exchange` 后，`provisioner.ensure` 自动移除旧记录并按新模板 `vi-roam-instance-arm` 重新部署（容器 `5fdeefa5c1ea`，`vi-roam:0.1.0-p4.2`，`VI_ROAM_VERSION=0.1.0-p4.2`，`healthy`），`/home/node/work/tc207-e2e-20261230/result.txt` 保持 `tc207-roam-e2e-ok`。
- **遗留 `roam_host` 观察**：
  - `gateway.db` 中升级前已创建的管理员记录保留了 `roam_host: "tc207-roam.local:1180"`，而零配置 `discovery-arm` 按 `/etc/vos/device-id` 发布 `vr-0f43c5-roam.local`。Traefik 的通用 `HostSNIRegexp` 与 Gateway 允许列表均兼容原有 `roam_host`，局域网全链路可用；若存量试点设备需要局域网 mDNS 继续解析旧域名，应在安装配置中显式保留 `VI_ROAM_LAN_HOST_PREFIX=tc207`。

## 安全边界、V-Scheduler、忙碌保护与双入口实机验收

- **动态源边界（`:1180`）**：拒绝 `Origin: https://evil.example.com:1180`、`Origin: https://192.168.1.99:1180` 及局域网伪造 `X-VOS-Device-Id: 0f43c5`（3/3 返回 `403`）。
- **V-Scheduler 发现与既有绑定保留**：`POST /app/com.ictrek.vi-roam/scheduler`（`action=status`）返回 `{"available":true,"status":"ready","disabled":false,"bound":true,"managed":"ac4368e5-0d4a-45e9-b20f-7b1b0a11bf8f","expires":"2027-03-30T07:06:48Z","count":3}`，在线 `tc207` V-Scheduler 与既有个人 Key 绑定均完整保留。
- **Gateway 忙碌保护与空闲升级**：
  - 在个人实例中启动真实后台 `coding-agent-worker`，`GET /admin/api/instances` 返回 `busy: true, active_tasks: 1`。
  - 忙碌期间调用 `POST /admin/api/instances/upgrade`（不带 `force`）返回 `409 Conflict`（`instance has active tasks; wait until idle or confirm force upgrade`），任务完整写出 `run-started\nrun-completed`。
  - 空闲后调用 `POST /admin/api/instances/upgrade` 返回 `200 {"status":"upgraded"}`；`/home/node/work/tc207-e2e-20261230/result.txt` 与 `/home/node/work/p42-arm-persist/worker.log` 均完好；`GET /admin/api/audit` 完整记录 `instance.upgrade` / `admin.login` / `auth.login`。
- **局域网工作台全链路（`tc207-roam.local:1180`）**：`/_pilot/reachable` `204`（`ACAO: https://192.168.1.207:1180`）、`/_pilot/start` `303`、`POST /_pi-roam/sign-in/owner/` 兑换 Pi 令牌后 `/_pi-roam/signed-in` `200`、`/_chord/web/base` `200`（CSP 含动态 `frame-ancestors https://192.168.1.207:1180`）、`/sw.js` `200`、真实 `/chord` WebSocket 返回 `HTTP/1.1 101 Switching Protocols`。
- **远程中继入口（`:1182` `web-internal`）**：自动分配 `0f43c5--r-f81f12de.d.ictrek.com`，`/_chord/web/base` `200`（CSP `script-src`/`connect-src`/`frame-ancestors` 均正确改写至 `0f43c5--r-f81f12de.d.ictrek.com` / `https://0f43c5.d.ictrek.com`），`/_pi-roam/signed-in` `200`，真实 `/chord` WebSocket 返回 `HTTP/1.1 101 Switching Protocols`。
- **容器异常重启恢复**：`docker restart vr-f81f12de873d156ef0c20039-roam-1` 后恢复 `healthy`，`result.txt` 完好，复验 `/_chord/web/base` `200`、`/_pi-roam/signed-in` `200`、`/chord` WebSocket `HTTP/1.1 101 Switching Protocols`。

## 同模板顺序升级（`0.1.0-p4.2` → `0.1.0-p4.3`）与平台缺陷复现

- 上传 `vi-roam_0.1.0-p4.3_pull.tar`（`#local:01MB37VAWXNMC0SN4V8XSN9448`），提交 `upgrade_async`（任务 `vos_platform-app_store_install-01MB37VAXZSG5JYB50CTDFBGH0`）`Completed`，最终 `installed_app_id=01MB37VAXG0EG71SFTMAXKZ3X8`、`manifest_version=0.1.0-p4.3`、`state=installed`、`runtime_ready=true`、`last_error=null`，四个 `*-arm` 服务全部 0 重启运行。
- **确认 `vos-platform-backend:1.1.0-20261226.2.g5cf116e6` 仍未修复 `compose_down` 误删子实例缺陷**：
  - `10:27:35Z` 日志再次出现：`docker_cleanup: 兜底清理: 删除残留容器（docker rm -f）成功 project=vos-app-com-ictrek-vi-roam-01mb37h7sqy91wztasx48cvns9 container_id=b9af8bdbd170`（`inspected=50 removed=1`）。
  - 同模板下约 24 秒后平台收敛按 `0.1.0-p4.3` `vi-roam-instance-arm` 模板自动拉起新容器 `5b3e7ac9c5c2`（`vi-roam:0.1.0-p4.3`，`VI_ROAM_VERSION=0.1.0-p4.3`），最终达 `healthy`，`result.txt='tc207-roam-e2e-ok'` 与 `worker.log='run-started\nrun-completed'` 完好保留。
- 临时凭据文件（`.vos_tok`、`.portal_cookie`、`.session.json`、`.admin_handle`）已从 `tc207:~/dev/build/vi-roam-candidate-p4.2/` 删除。

## 影响范围与未验证项

- `tc207` 持久变化：Vi Roam 顺序升级至 `0.1.0-p4.3`（`arm-cpu`），管理员个人实例迁移至 `vi-roam-instance-arm`（`vi-roam:0.1.0-p4.3`、`healthy`），保留既有 `tc207-e2e-20261230/result.txt` 并新增测试目录 `/home/node/work/p42-arm-persist/worker.log`。
- 未验证：`tc207` 未执行新的真实浏览器 UI 截图（已在 `p0.17` 实机浏览器通过）、`syft` CycloneDX SBOM（`tc207` 未预装 `syft`）、WebKit/移动端、16 分钟以上续期回归，以及 `vos-console` 上线子源解析后的公网远程冒烟。
