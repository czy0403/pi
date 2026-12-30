# P4.1 / P4.2 通用多架构包与 tc201（AMD64）实机验收

2026-12-30 CST，tc201（Linux x86_64 `amd-cpu`，宿主名 `ictrek`，`device_id=8b0d13`，`192.168.1.201`，VOS `1.1.0-20261224.3.gf75a2496`，Traefik `3.6.10`，V-Scheduler 未安装）。Pi 基线 `b73d4095c5`，本次 P4.1 通用包与多架构改动全部位于 `ictrek.app/`，未修改上游 Pi 源码或依赖锁文件，未提交/推送代码、未推送镜像或写入飞书发布表。

## AMD64 构建与离线运行时校验

- **Go / Python 单测**：`p0/gateway/test_verify_gateway.py`（10/10）、`p0/discovery`（3/3）、`p0/egress`（5/5）、`p0/provisioner`（4/4）、`p0/gateway`（26/26，含新增 `universal_test.go`）在 `tc201`（Go `1.26.0`）全部通过 `go vet` 与 `go test -count=1 -race`。
- **Gateway 镜像（`linux/amd64`，`FROM scratch`）**：
  - `vi-roam-gateway:0.1.0-p4.2`（复标 `0.1.0-p4.3`），ID `sha256:6621de479d4de5e128168e57ee941eafe2809e3fadfd09dd4b7ccaa485d83eb7`，`40,760,363` 字节。
  - `build-gateway.sh --arch amd64` 与 `verify-gateway.py` 校验 `/gateway`、`/mdns`、`/egress`、`/provisioner` 全部为静态 ELF64（无 `PT_INTERP`/`DT_NEEDED`）且通过 `FROM scratch` 启动冒烟（并修复了 `/mdns` 常驻等待网卡场景的校验超时问题）。
- **个人实例镜像（`linux/amd64`，精简运行版）**：
  - `vi-roam:0.1.0-p4.2`（复标 `0.1.0-p4.3`），ID `sha256:5f7bb83278e2f2df1010de523458f3f0e3cc8951c87b6cbdb7e59aa28b106277`，`974,951,542` 字节（`/opt/pi` 占用 `196,039,006` 字节，Pi Roam `1.12.0`）。
  - 离线 `--network none` 容器运行 `verify-runtime.sh` 通过：`tools verify` 23/23 通过（`tools.lock.json` `arch=amd64`），`ictrek.environment`、`ictrek.scheduler`、`ictrek.vos-frame` 三个托管插件全部加载，`/bridge/run/control` `POST /login` 成功。
- **通用多架构 pull 候选包**（无任何设备绑定占位符，同时包含 `amd-cpu`/`arm-cpu` 与 `projects/vi-roam-instance-{amd,arm}`）：
  - `vi-roam_0.1.0-p4.2_pull.tar`：SHA-256 `9f27cdf3e36773d20ca3f7ccc9a875a198b76c5009613cb6511c7e29210421c5`
  - `vi-roam_0.1.0-p4.3_pull.tar`：SHA-256 `cffe316bf978360d5e22c60318f41f69a0c72e7430aca97e6bdb4f10a0768f8c`
  - 首次上传实机发现 `src/configs.yml` 中 flow-style YAML 英文描述含未加引号逗号触发 VOS `LocalizedText` 解析失败（`10113`），已改为块级 YAML 并在 `scripts/package.sh` 中补加全量 `LocalizedText` 严格校验。

## VOS 安装、自动发现与双入口实机验收

- **商店上传与 Caps 兼容性预检**：
  - `POST /v1000/app-store/upload_app` 上传 `0.1.0-p4.2` 返回 `#local:01MB332BHT3K66V59ZNFEK1M7A`。
  - `catalog/app_detail` 实测 `amd-cpu` 为 `caps_compatible=true`（`prefer_caps={arch: amd64}`），`arm-cpu` 为 `caps_compatible=false`（`conflicts=['amd-cpu']`）。
- **零配置安装**：
  - `POST /v1000/app-store/install_async` 选择 `profiles: ["amd-cpu"]`、`user_configs: {}`，任务 `vos_platform-app_store_install-01MB332BJ64KEX9HXA708G775S` `Completed`；`installed_app_id=01MB332BJ3YJD3KHKP3ZQR0XB9`，状态 `installed`、`runtime_ready=true`、`last_error=null`。
  - 四个 `*-amd` 服务均以 0 重启运行：
    - `discovery-amd` 自动发现物理网卡并发布：`publishing vr-8b0d13-roam.local. (+ per-user slugs) on eno1 (192.168.1.201)`，同时向私有卷 `/meta/host-lan-ips` 写入宿主局域网 IP。
    - `gateway-amd` 自动读取 `/etc/vos/device-id`：`gateway started (host=vr-8b0d13-roam.local:1180 remote_device=8b0d13)`。
- **动态源边界与按需个人实例**：
  - `:1180` 门户拒绝 DNS 重绑定源 `https://evil.example.com:1180`、非本机内网 IP `https://192.168.1.99:1180` 以及局域网伪造 `X-VOS-Device-Id: 8b0d13`（3/3 返回 `403`）。
  - 管理员经真实 VOS OAuth2 PKCE（`/v1000/oauth2/authorize/confirm` → `/app/com.ictrek.vi-roam/exchange`）在无 `PLATFORM_HOST` 环境变量下自动按 `vi-roam-instance-amd` 模板部署个人实例 `vr-f81f12de873d156ef0c20039-roam-1`（`vi-roam:0.1.0-p4.2`，`healthy`），自动分配 `vr-8b0d13-f81f12de-roam.local:1180`。
  - 局域网全链路通过：`/_pilot/reachable` `204`（`ACAO: https://192.168.1.201:1180`）、`/_pilot/start` `303`、兑换真实 Pi 片段令牌后 `/_pi-roam/signed-in` `200`、`/_chord/web/base` `200`（CSP 含动态 `frame-ancestors https://192.168.1.201:1180`）、`/sw.js` `200`、真实 `/chord` WebSocket 返回 `HTTP/1.1 101 Switching Protocols`。
  - 远程中继入口（`:1182` `web-internal`）通过：自动识别 `device_id=8b0d13` 并分配 `8b0d13--r-f81f12de.d.ictrek.com`，CSP `script-src`/`connect-src`/`frame-ancestors` 完整改写，真实 `/chord` WebSocket 返回 `HTTP/1.1 101 Switching Protocols`。
  - V-Scheduler 未安装场景降级正常：`/app/com.ictrek.vi-roam/scheduler` 返回 `{"available":false,"status":"not_installed",...}`。

## 忙碌实例升级与重启恢复验收

- **Gateway 忙碌保护与空闲升级（通过）**：
  - 在个人实例中启动真实后台工作进程（`coding-agent-worker`），`GET /admin/api/instances` 准确报告 `busy: true, active_tasks: 1`。
  - 忙碌期间调用 `POST /admin/api/instances/upgrade`（不带 `force`）返回 `409 Conflict`（`instance has active tasks; wait until idle or confirm force upgrade`），任务不受干扰并完整写完 `run2-started -> run2-completed`。
  - 任务结束后再次调用 `POST /admin/api/instances/upgrade` 返回 `200 {"status":"upgraded"}`，容器重建为 `healthy`，`/home/node/work/p42-persist/` 下测试文件全部保留，审计日志完整记录 `instance.create` / `admin.login` / `instance.upgrade` / `auth.login`。
- **容器异常重启恢复（通过）**：
  - `docker restart vr-f81f12de873d156ef0c20039-roam-1` 后恢复 `healthy`，持久文件完好，重新登录 `/_chord/web/base` `200` 且 `/chord` WebSocket 返回 `HTTP/1.1 101 Switching Protocols`。
- **实测发现 VOS 平台侧升级缺陷（需平台侧跟进）**：
  - 在 `tc201`（`vos-platform-backend:1.1.0-20261224.3.gf75a2496`）执行主应用 `upgrade_async`（`0.1.0-p4.2` → `0.1.0-p4.3`，任务 `vos_platform-app_store_install-01MB33884KCAJ1T46NWR50X89K`）时，主应用的 `Activities::compose_down` 残留兜底清理误删了 `io.vos.platform.kind=app-project` 的子项目容器（日志：`docker compose down 成功（残留兜底清理完成） project=vos-app-com-ictrek-vi-roam-... inspected=26 removed=1`），导致正在运行的任务被中断；约 10 秒后平台收敛按 `0.1.0-p4.3` 模板自动拉起新容器（`vi-roam:0.1.0-p4.3`，`VI_ROAM_VERSION=0.1.0-p4.3`，`healthy`），持久卷 `vr-f81f12de873d156ef0c20039_home` 中的文件完好无损。
  - 该行为违背 VOS 应用规范 §3.9「实例不随应用升级而重建（存续语义）」，需在 `vos-platform-backend` 的 `compose_down` 残留清理逻辑中排除 `io.vos.platform.kind=app-project` 容器（或在更新版 `vos-platform-backend` 上复验确认是否已修复）。

## 影响范围与未验证项

- `tc201` 持久变化：安装 Vi Roam `0.1.0-p4.3`（`amd-cpu`）、创建管理员个人实例 `vr-f81f12de873d156ef0c20039-roam-1` 及测试目录 `/home/node/work/p42-persist/`；保留运行环境供核查。
- 未验证：`tc201` 本机无 V-Scheduler/Ollama 推理服务（未在 `tc201` 做真实本地模型推理，该项已在 `tc35`/`tc207` 通过）、`syft` CycloneDX SBOM（`tc201` 未预装 `syft`）、WebKit/移动端浏览器、16 分钟以上续期回归，以及 `vos-console` 上线子源解析后的公网远程冒烟。
