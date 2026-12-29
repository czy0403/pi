# p0.14 多用户独立实例与 P1 离线/存储保护实机验收

2026-12-29，tc35（ARM64 `arm-cpu`，VOS `1.1.0-20261226.2.g5cf116e6`，Traefik `3.6.10`）。Pi 基线 `842d021174`，改动仅位于 `ictrek.app/`，未修改上游 Pi/Chord 源码或依赖锁文件。本地改动未提交、未发布。

## 升级与构建记录

- tc35 从 `0.1.0-p0.13.3` 经正常 VOS `upgrade_async` 依次升级至 `0.1.0-p0.14`、`0.1.0-p0.14.1`、`0.1.0-p0.14.2`、`0.1.0-p0.14.3` 与 `0.1.0-p0.14.4`（无卸载、无强制升级）。`0.1.0-p0.14.4` 移除了面向用户的 `ca.crt` 下载端点与入口页手工装根证书引导。最终任务 `vos_platform-app_store_install-01MB0NP5VWCQQ7E5QVPZAEWRYN` 为 `Completed`，应用状态 `installed`、`runtime_ready`。
- 最终镜像：`vi-roam-gateway:0.1.0-p0.14.4`（`274c195c9325`）、`vi-roam:0.1.0-p0.14.2`（`c6e1f5b0d893`，23 项 `tools verify` 通过，内置 `vos-frame` 通过 `pi-roam plugin check`）。候选包 `vi-roam_0.1.0-p0.14.4_pull.tar` SHA-256 为 `043d09847384bae4a4ca32053c4c7255b7a16ae7b946bac776174ae39de5f174`。
- 升级期发现并修复两个实机问题：
  1. VOS 升级主应用后会按新版子项目模板重建已有实例 `vr-f81f12de873d156ef0c20039`，历史目录属主为 `root:root` 导致非特权实例监听 `EACCES`。通过 `provisioner`（仅追加 `CHOWN` 能力，无 `DAC_OVERRIDE`）在 `MkdirAll` 后统一修复 `vr-*` 目录及 `run/` 属主为 `1000:1000`，并移除旧单用户命名桥接卷，使历史用户与新用户统一走 `${VOS_PROJECT_DATA_PATH}` 独立目录。
  2. VOS 应用令牌仅声明最小权限 `platform:app:manage` 时，轮询 `/v1000/async-task/get` 返回 `10002`。改为直接轮询 `/v1000/app/projects/status`，在不扩大应用权限面的前提下完成按需部署与停机等待。

## 核心改动

- **多用户实例注册表与按需编排**：`p0/gateway/store.go` 在 `${VOS_APP_STORAGE_PATH}/gateway/gateway.db` 持久化 SQLite 实例绑定（`sub_digest` → `compose_project` / `roam_host` / `status`），自动兼容迁移已有绑定。新增独立只读容器 `p0/provisioner`（读取 `${VOS_APP_CONTEXT_PATH}/access-token`，仅通过私有 Unix 套接字服务 `gateway`，严格限定 `com.ictrek.vi-roam` / `vi-roam-instance` / `vr-[a-f0-9]{24}`，停机恒设 `remove_volumes: false`）。
- **每用户分源、发现与本地开发回退证书**：每名新用户分配独立单级 mDNS 域名 `m112-<8hex>-roam.local:1180`；Traefik 使用 `HostSNIRegexp` 透传；`p0/discovery` 按设备前缀响应主名与每用户域名；`p0/gateway/tls.go` 保留 `ROAM_TLS_DIR` 作为正式公信证书接入点，未挂载正式证书时在 `/state/tls/` 持久化内部自签证书链供开发/内测回退并拒绝未登记 SNI，不向用户提供单机根证书下载或手工导入引导。
- **多实例出口与插件自动接入**：`p0/egress` 为每个 `/instances/vr-*/run` 维护独立的联网策略与活跃连接追踪；`p0/instance/bridge.mjs` 自动为新实例启用 `ictrek-vos-frame`（读取 `PLATFORM_HOST`）且不与历史手工安装的插件冲突。
- **P1 离线启动与存储失败保护**：主 Compose 与子项目 Compose 统一配置 `pull_policy: missing`、`/var/run/vos/apps/com.ictrek.vi-roam` 易失挂载（`create_host_path: true`）与持久化路径严格挂载（`create_host_path: false`），在 `scripts/package.sh` 内置 `scripts/check_offline.py` 校验；`gateway` 与 `bridge.mjs` 启动前执行可写性与完整性探测，存储缺失或只读时立即失败退出。

## 单元测试与实机验收

- **单测**：`p0/discovery`（1/1）、`p0/egress`（3/3，含双实例策略隔离）、`p0/provisioner`（2/2，含并发去重与令牌轮换重读）、`p0/gateway`（15/15，含多用户分配、跨用户拒绝、禁用停机、持久化 CA 与存储 fail-closed）全部通过 `go vet` 与 `go test -race`；`p0/instance/catalog.test.mjs` 4/4 通过。
- **既有所有者回归**：`vr-f81f12de873d156ef0c20039`（`m112-roam.local:1180`）正常升级至 `0.1.0-p0.14.2` 且 `healthy`；真实 OIDC PKCE 换票、基于 `ca.crt` 校验的 TLS 握手、`/_chord/web/base` 200、`~/work/vi-roam-p013-j2w` 文件及 V-Scheduler 绑定（`bound=True`）全部保留；未登记 SNI `m112-deadbeef-roam.local` 在 TLS 握手阶段被拒绝。
- **新普通用户按需部署与并发去重**：创建临时 `normal_user` 账号 `vi_roam_p014_tmp`。未授权前 `projects/list` 无该用户实例；双并发首次 `exchange` 均返回 200 且指向同一 `m112-8fd4d523-roam.local:1180`，平台仅部署 1 个 `vr-8fd4d523c37445b9b756dda6` 实例；新实例自动挂载 `ictrek-vos-frame`，同张持久根 CA 验签通过，`/_pilot/start` 303、`/_chord/web/base` 200、`/sw.js` 200。
- **跨用户隔离**：User A 票据提交至 User B 域名返回 403；User A 与 User B 会话 Cookie 交叉访问均返回 401；双方 `~/work` 文件互相不可见；User B 将出口收紧为 `isolated` 时，User A 保持 `internet`。
- **账号禁用与恢复**：禁用 User B 后，既有双句柄 `renew` 及工作台请求立即返回 401，`provisioner` 自动停用并移除 `vr-8fd4d523c37445b9b756dda6` 容器，同时保留 `vr-8fd4d523c37445b9b756dda6_home` 卷；重新启用并登录后实例自动恢复，原测试文件 `user-b-p014.txt` 内容完整保留。
- **删除后同名重建隔离**：删除 User B 并保留旧卷，再以相同用户名重建新账号，获得新 `sub`、新项目 `vr-6c96e6376b22b41939b2a072` 及新域名，无法访问旧用户文件。测试结束后临时账号、项目与测试卷已全部清理，仅保留原有 `vr-f81f12de873d156ef0c20039`（`deployed`、`healthy`）。
- **P1 离线与存储保护**：`docker restart` 网关容器后 TLS 证书链签发者指纹保持一致；`GET /app/com.ictrek.vi-roam/ca.crt` 返回 404（不向用户暴露单机根证书下载）；只读 `/state` 挂载触发网关立即非零退出（`rc=1`），缺失 `HOME` 触发实例 `bridge.mjs` 立即失败退出；`--network=none` 冷启动网关成功提供入口页、样式、字体与 `/sw.js`（全 200）；`scripts/check_offline.py` 正向通过当前包，并成功拦截篡改后的主 Compose 与子项目 Compose 负例包。

## 未验证与后续事项

- **普通浏览器零配置证书信任（低优先级，暂缓）**：
  - **现状问题**：局域网未挂载公信证书时，普通浏览器直接访问每用户 `.local` 工作台域名会触发自签证书告警，当前仅依赖 `open-pilot` 指纹核验或在浏览器告警页手工确认。
  - **排除方案**：不采用“每台设备生成自签根 CA 由用户下载并手工导入系统/浏览器信任库”的做法——下载不会自动获得信任、跨端导入体验差且违背根证书最小信任原则。
  - **建议正式方案**：① 主方案为**平台受控公共域名 + ACME DNS-01 自动签发公信通配叶证书**（设备本地生成私钥，平台提供受限 DNS-01 代理，通过 `ROAM_TLS_DIR` 或平台统一证书通道挂载并自动轮换；局域网配合本地 DNS 解析到内网 IP，外网可与 `p0.16` 远程入口复用域名体系）；② 封闭企业内网作为补充，由 IT 通过 MDM/域控统一分发内网 CA，不由应用页面引导个人手工安装。该问题当前优先级不高，留待与平台侧域名/证书能力及 `p0.16` 联动。
- WebKit 及移动端尚未实测。
- 外部 VOS 目录授权、Gateway 管理页、独立预览入口与协作邀请留待 `p0.15`（P3）。
- 默认远程入口与跨设备恢复留待 `p0.16`；多架构构建与正式发布流水线留待 P4。
