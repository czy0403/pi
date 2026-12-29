# p0.15 P3 工作环境扩展、运维管理、独立预览与协作实机验收

2026-12-29，tc35（ARM64 `arm-cpu`，VOS `1.1.0-20261226.2.g5cf116e6`，Traefik `3.6.10`，Chrome `159.0.8154.113`）。Pi 基线 `5b0c978ef9`，改动仅位于 `ictrek.app/`，未修改上游 Pi/Chord 源码或依赖锁文件。本地改动未提交、未发布，未推送正式镜像或写入飞书发布表。

## 升级与构建记录

- tc35 从 `0.1.0-p0.14.4` 经正常 VOS `upgrade_async` 依次升级至 `0.1.0-p0.15`、`0.1.0-p0.15.1` 与 `0.1.0-p0.15.2`（无卸载、无清卷、无强制升级）。最终任务 `vos_platform-app_store_install-01MB0YG4FS2A933GSPMPNFTKWT` 为 `Completed`，应用状态 `installed`。
- 最终镜像：`vi-roam-gateway:0.1.0-p0.15.2`（`5924190cd9a2`）、`vi-roam:0.1.0-p0.15`（`6328c5945b91`，23 项 `tools verify` 全部通过，内置 `environment` / `scheduler` / `vos-frame` 插件就绪）。候选包 `vi-roam_0.1.0-p0.15.2_pull.tar` SHA-256 为 `a374d2d92a247e1ccfc68236905ecf67ce5fca1ca4ca5d784f9b270377ab9d0c`，内置 `scripts/check_offline.py` 校验通过。
- 实机升级与联调期间发现并修复三个问题：
  1. **`provisioner` 目录准备权限（`0.1.0-p0.15.1`）**：`p0.14` 遗留实例目录 `vr-f81f12de873d156ef0c20039` 及 `projects/` 属主为 `1000:1000`（`0755`），`provisioner` 以 `uid 0` + 仅 `CAP_CHOWN`（无 `CAP_DAC_OVERRIDE`）运行，启动修复时创建 `empty-ext` 触发 `EACCES` 且原逻辑静默忽略，导致平台 `app_readiness` 补拉既有实例失败。在 `p0/provisioner/main.go` 中加锁后利用 `CAP_CHOWN` 临时切换目录属主为 `0:0` 完成 `run/`（`1000:1000` `0700`）与 `empty-ext/`（`0:0` `0555`）创建后再还原为 `1000:1000`，并显式返回错误；修复后既有实例在升级完成数秒内自动补拉至 `vi-roam:0.1.0-p0.15` 且 `healthy`。
  2. **外部 VOS NAS 目录补充组（`0.1.0-p0.15.2`）**：VOS NAS 的用户目录与公共目录属主为 `VOS_SHARE_PATH_UID:GID`（`65534:65534`），初始模式为 `2770`（`drwxrws---`）。在 `src/projects/vi-roam-instance/docker-compose.yml` 中为 `roam` 追加 `group_add: ["${VOS_SHARE_PATH_GID:-65534}"]`，保持容器以非 root `1000:1000` 运行且既有 `vr-*_home` 卷无需迁移，同时未授权槽位仍指向 `0:0` `0555` 的 `empty-ext`（写入拒绝）。
  3. **`window.vos_platform` 异步注入等待（`0.1.0-p0.15.2`）**：按 VOS `iframe-bridge.md`，宿主在 iframe `load` 后才注入 `window.vos_platform`。在 `p0/gateway/index.html` 与 `p0/gateway/admin.html` 中增加 `waitForVosPlatform()`（50ms 轮询、3s 超时），确保首帧及后续 `locale-change` / `theme-change` 事件可靠同步。

## 核心改动

- **Gateway 管理页、资源限制与 30 天审计日志**：`src/manifest.yml` 声明 `com.ictrek.vi-roam:admin:manage`（维持 `platform:app:manage` 最小权限）；`src/routers.yml` 新增独立管理员入口 `id: admin`（`order: 219`）；`p0/gateway/admin.go` 与 `admin.html` 通过 `/v1000/me/permissions` 实时鉴权，提供实例状态/镜像版本/实时 cgroup 用量、CPU/内存/PID 限额修改、启停、忙碌检测升级（`409` 提示 + 确认强制）、脱敏日志及 30 天自动清理审计查询。
- **外部 VOS 目录授权与撤权隔离**：子项目 Compose 增加 4 个隔离挂载槽（`EXT_RO_1/2` 只读、`EXT_RW_1/2` 显式读写，未启用回落每实例私有 `0:0` `0555` `empty-ext`，不挂载 `VOS_APP_EXPOSED_PATH` 根目录）；`p0/gateway/mounts.go` 按用户严格过滤自身 `user_directory` 与 `public_directory`，默认 `ro`、禁止越权提 `rw`，支持撤销及 VOS 管理员 `exposed_path/revoke` 后自动收敛重部署；`p0/instance/bridge.mjs` 仅维护激活槽位的 `~/external/<label>` 软链并提供 `/metrics` 与脱敏 `/logs`。
- **独立分源开发服务预览与分享撤销**：Traefik `HostSNIRegexp` 与 `p0/discovery` 扩展支持 `<prefix>-<8hex>-preview.local:1180`；`p0/gateway/preview.go` 与 `bridge.mjs` 使用独立预览源和 `__Host-roamPreview-*` Cookie，剥离上游 `Set-Cookie`，拒绝 `43127/43128/43129/43130` 保留端口；默认仅本人可见，支持按同 VOS 用户名分享，禁止匿名公开链接，撤销分享时立即取消活跃租约 context 断开连接。
- **工作区协作邀请、角色边界与共享会话 SSH 限制**：`p0/gateway/collab.go` 仅限同 VOS 用户邀请，默认 `viewer`（网关层阻止写请求），提权至 `participant`/`editor` 须传 `risk_confirmed=true`（否则返回 `428`），受邀租约禁调所有者管理/模型/目录/分享接口；`p0/egress` 新增每实例 `ssh-policy` 控制套接字，在共享会话激活且未显式允许 SSH 时阻断 `:22` 与 `ssh.*`；撤权立即失效受邀租约、恢复 SSH 策略并回报运行中任务供所有者一键停止。

## 单元测试与实机验收

- **单测与静态校验**：`p0/discovery`（1/1）、`p0/egress`（4/4，含 `TestSSHRestrictionInSharedSession`）、`p0/provisioner`（3/3，含 `TestProvisionerLimitsExtMountsAndExposed`）、`p0/gateway`（19/19，含 `p015_test.go`）全部通过 `go vet` 与 `go test -race`；`node --check p0/instance/bridge.mjs` 与 `p0/instance/catalog.test.mjs`（4/4）通过；`scripts/package.sh` 内主/子项目 `docker compose config` 与 `scripts/check_offline.py` 全部通过。
- **既有所有者兼容迁移回归**：`vr-f81f12de873d156ef0c20039`（`m112-roam.local:1180`）自动升级至 `vi-roam:0.1.0-p0.15` 并保持 `healthy`；`groups=1000(node),65534(nogroup)`，默认限额 2 CPU / 3072 MiB / 256 PIDs 生效，未授权 `/ext/rw-1` 写入返回 `Permission denied`；真实 OIDC PKCE 登录、`/_chord/web/base` 200、`~/work/vi-roam-p013-j2w` 文件及 V-Scheduler 绑定（`bound=True`）全部保留。
- **管理页导航、权限边界与运维动作**：
  - VOS `/v1000/app/routes` 返回 `workspace`（`order: 218`）与 `admin`（`order: 219`）双页面；`/v1000/rbac/permission/list` 已注册 `com.ictrek.vi-roam:admin:manage`。
  - 临时普通账号 `vi_roam_p015_b` 请求 `/admin/exchange` 及无效 handle 请求 `/admin/api/{instances,logs,audit}` 均返回 `403`，审计记录 `auth.denied`。
  - 管理员 `admin` 登录 `/admin/exchange` 返回 `200`；`/admin/api/instances` 返回实时 cgroup 用量（`reachable=true`，含内存、CPU 与 PID 计数）；对临时用户 A 实例修改限额（1.5 CPU / 2048 MiB / 192 PIDs，`apply_now=true`）实时生效于 Docker `HostConfig`；实例含模拟活跃 `coding-agent` 进程时 `upgrade`（`force=false`）返回 `409 Conflict`（`busy=true, active_tasks>=1`），`force=true` 升级成功；`stop` 后容器停止且 `vr-*_home` 卷完整保留，`start` 后恢复运行且 `~/work/keep.txt` 完整保留；脱敏日志与 30 天审计日志完整覆盖 19 类事件且扫描确认无明文密码/Token/Cookie/Handle 泄露。
- **外部 VOS 目录授权、用户隔离与撤权收敛**：
  - 通过 VOS `/v1000/app/exposed_path/grant` 授权用户 A 的 `user_directory`（`rw`）与临时公共目录 `public_directory`（`ro`）。
  - 用户 A 在 `/mounts` 仅见自身目录与公共目录；尝试将只读公共目录以 `rw` 挂载返回 `403`；在 VOS 原生 `2770 65534:65534` 权限窗口下，显式 `rw` 挂载可写入并经宿主机目录验证落盘；默认（不传 `mode`）按 `ro` 挂载后容器内 `~/external/user-vi_roam_p015_a` 可读不可写；用户 B 在 `/mounts` 仅见公共目录，看不到且强行挂载用户 A 目录返回 `403`。
  - 用户 A 主动 `unmount` 后软链与挂载清除；重新挂载后管理员调用 VOS `/v1000/app/exposed_path/revoke`，用户 A 刷新 `/mounts` 触发 `reconciled=true` 自动重部署，容器内软链与访问权限立即移除。
- **独立开发服务预览与分享撤销**：
  - 拒绝 `43127/43128/43129/43130` 保留端口（全 `400`）；在用户 A 实例内启动 `127.0.0.1:38080` HTTP+WebSocket 服务并创建预览，分配独立源 `m112-cfcad5ea-preview.local:1180`。
  - 本人访问返回 `200`，响应头剥离上游 `Set-Cookie`；预览 Cookie 访问工作台与工作台 Cookie 访问预览均返回 `401`（跨源隔离）。
  - 未获分享的用户 B 调用 `/preview-exchange` 返回 `403`；分享给用户 B 后可正常 HTTP `200` 并建立实时 `wss://.../ws` 连接收到推送帧；撤销分享后用户 B 的活跃 WebSocket 在 `0.01s` 内立即断开，旧 Cookie 返回 `401`，旧链接再次 `/preview-exchange` 返回 `403`。
- **工作区协作邀请、角色边界与共享会话 SSH 限制**：
  - 邀请用户 B 直接授予 `participant` 且未传 `risk_confirmed=true` 返回 `428`（`risk_required=true`）；默认邀请为 `viewer` 且 `allow_ssh=false`。
  - 用户 B 加入后 `GET /_chord/web/base` 返回 `200`，写请求 `POST` 被网关层拦截返回 `403`，使用受邀 handle 调用 `/mounts` / `/previews` / `/collab` / `/scheduler` 均返回 `401`。
  - 共享会话激活且 `allow_ssh=false` 时，用户 A 实例内执行 `ssh -p 443 git@ssh.github.com` 失败（`rc=255`），通过 `127.0.0.1:43129` 连接 `ssh.github.com:443` 与 `github.com:22` 均被 `egress` 返回 `HTTP/1.1 403 Forbidden`。
  - 确认风险后提权至 `participant`（`200`），在实例内运行模拟活跃任务后执行 `revoke`：返回 `revoked=true, running_tasks=1, busy=true`；用户 B 旧 Cookie 立即 `401`、旧链接 `403`；`egress` SSH 策略恢复放行（`HTTP/1.1 200 Connection Established`）；调用 `stop_tasks` 后模拟活跃任务终止且 `/metrics` 恢复 `busy=false`。
- **语言与主题适配（实机 Chrome）**：使用本机 `Chrome/159.0.8154.113` 直连 `tc35` 已部署的 `/app/com.ictrek.vi-roam/admin` 与同源 iframe `/app/com.ictrek.vi-roam/`，模拟 VOS `load` 后延迟注入 `window.vos_platform` 及 `locale-change` / `theme-change` 事件，核实管理页与外部目录/预览/协作弹窗在 `zh-CN`+浅色（`oklch(0.9914 0 0)`）与 `en`+深色（`oklch(0.2227 0 0)`）间准确切换。
- **清理核验**：测试结束后临时账号、临时公共目录（DB 记录及宿主机空目录）、临时 `exposed_path` 授权（恢复 `10208`）、临时子项目与测试卷已全部清理；`tc35` 仅保留原有 `vr-f81f12de873d156ef0c20039-roam-1`（`vi-roam:0.1.0-p0.15`，`healthy`）及 `0.1.0-p0.15.2` 网关套件。

## 未验证与后续事项

- **已发现的 VOS 平台侧 `exposed_path` 权限覆写问题（待平台侧修复，已提交 [ictrektech/ictrek-monorepo#11](https://github.com/ictrektech/ictrek-monorepo/issues/11)）**：
  - **现象与根因**：`vos-platform-backend`（`1.1.0-20261226.2.g5cf116e6`）中 `nas/shares/cmd.rs` 创建的用户目录与公共目录为 `2770 65534:65534`（支持补充组 `65534` 读写）；但 `domain/app/exposed_path/layout.rs:262` 与 `executor.rs:155-157` 在每次 `exposed_path` 收敛（包括同应用后续 `grant` 或每 60 秒周期 `reconcile_all`）时都会对已挂载目标执行 `mkdir_p`，并因 `(0o2770 & 0o755) != 0o755` 调用 `set_permissions(0o755)`，将已挂载的真实 NAS 目录权限覆盖为 `0755 65534:65534`（剥离 `g+w` 与 `setgid`）。
  - **影响与建议**：被平台覆盖为 `0755` 后，非 `65534` UID 容器（如 Vi Roam 的 `uid=1000` + 补充组 `65534`）在 `ro` 下仍可读，但在 `rw` 下写入会遭遇 `Permission denied`。建议平台侧在 `exposed_path` 收敛中跳过对已挂载目标的 `MkDir` / `set_permissions(0o755)`（避免篡改真实 NAS 目录的 `2770` 与 `setgid`）。
- WebKit 及移动端浏览器尚未实测。
- 默认远程入口、跨设备任务恢复与公信证书联动留待 `p0.16`；`amd-cpu` 多架构构建与验收、含忙碌实例的升级与失败恢复、正式发布流水线与中英文用户文档留待 P4。
