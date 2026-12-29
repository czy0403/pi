# P0-B 实机可行性报告

2026-12-28 CST，tc35（aarch64，VOS 1.1.0-20261224.3.gf75a2496），Chrome 159.0.8154.113，Playwright 独立配置。**单用户、独立 HTTPS 来源的原生工作台可运行。P0-B 尚未通过整体验收。** [操作入口](../README.md)

## 安装与升级

- 本机 fork 起点 0d11b1d57f，开始时干净。候选包含未提交的 ictrek.app 改动，未改 Pi、Chord 或上游锁文件。复用已验证的 ARM64 Pi Roam 1.12.0 开发镜像文件层（本机 41f231fa7bc9），仅转移镜像，不转移开发卷、登录及用户文件。两个候选镜像均在 tc35 构建，未推送。
- 应用 com.ictrek.vi-roam，arm-cpu，VOS 上传后通过 install_async 安装 0.1.0-p0.1，依次 upgrade_async 到 p0.2、p0.3、p0.4。非强制安装或升级。最终升级任务为 Completed。app/detail 返回 installed、0.1.0-p0.4、arm-cpu。
- Gateway 镜像 vi-roam-gateway:0.1.0-p0.4（130b96643f46），实例镜像 vi-roam:0.1.0-p0.1（ba106baa4cf5）。内部包仅可用于已载入对应本地镜像的设备。vi-roam_0.1.0-p0.4_pull.tar 的 SHA-256 为 975646e665bddea6f6b6f34c78ac27503246074e635c1d49f4760424533d7165。外层仅 app.tar.gz，核过主、子 Compose 实际镜像，权限检查及 Compose 配置校验通过。
- 子项目清单 vi-roam-instance 可见，首次调用 deploy_async 后保留同一个实例记录。升级时观察到容器被移除后重建，主应用已 installed、项目仍 deployed 时 runtime.aggregate_state 一度为 absent。升级 p0.4 后约 60 秒容器重新创建，随后 healthy。两次重建后原插件仍在。最终 list 仅一项，status 显示 running、healthy。未验证忙碌任务连续性。升级后先查 status，不要看到 absent 就重复 deploy 或清理卷。

## 已验证的访问路径

| 检查 | 结果 |
| --- | --- |
| 平台接口 | 规范 3.23.0 中单数路径 GET /v1000/app/project/list 实机 404。复数 /v1000/app/projects/ 下的 manifest、list、status、deploy_async 可用。挂载源码 router.rs 对读写均调用 platform:app:manage。用管理员单独部署，未给 Gateway 挂应用令牌、平台管理权限或 Docker Socket。 |
| 绑定 | 预先绑定一个已授权账号的 UserInfo sub 摘要，账号 enable 为数字 1。Gateway 仅从固定平台 token 端点换取应用令牌，在服务端检查 userinfo。平台令牌不下发给 Pi。每次授权产生 30 秒一次性票据，换取 15 分钟的独立授权。重复授权复用同一项目。未实现首次登录自动创建、SQLite 绑定表或多租户调度。 |
| 内嵌 | VOS 应用抽屉显示 Vi Roam → 工作台。真实 Fastpath 取消后重试成功，未勾选 90 天免确认。修复原先 no-referrer 导致表单 Origin 为空的问题。通过 Pi 原生 plugin install 安装 ictrek.vos-frame，仅允许固定 VOS 来源嵌入。不移除上游 CSP。 |
| 独立窗口 | 标准授权码、S256 PKCE、回调、换票、原生一次性登录成功。独立窗口仍由 VOS 来源的入口页包含另一个来源的工作台。原生页面显示 Node、Coding 等控件，window.vos_platform 为 undefined。 |
| 重连与退出 | Playwright 转发真实 /chord 流量，中断连接后观察到 /_pi-roam/signed-in 200、新 WebSocket 及回包。修复误删原生 Pi Bearer 和窗口共享单个授权 Cookie 的问题。两个入口同时打开，独立窗口退出后内嵌页仍返回 200，刷新恢复工作台。最后退出返回 204，原浏览器再次请求工作台返回 401。 |
| 运行边界 | Pi 以 node 用户运行，network_mode 为 none，无宿主端口。Gateway 通过专用卷中的 Unix 套接字与实例通信，仅 Gateway 暴露测试 HTTPS 端口。Gateway 的单次票据竞争、凭据过滤、未授权拒绝、独立窗口授权四项测试通过，go vet 与 go test -race 通过。 |

## 未通过与未验证

- **Service Worker 注册失败**。Chrome 经 SSH 核对的公钥指纹启动后，工作台页内请求 /sw.js 可返回 200，但注册请求返回 401，没有可用的 Gateway 会话 Cookie。未开放匿名访问。在线工作台可用，离线缓存和恢复尚未通过。
- **默认远程入口未验证**。本次直接访问设备 IP 的 1180 和 43129，Mac 经专用网络到达设备，测试域名通过隔离 Chrome 解析。未获得可用的默认远程隧道入口。不能用此次结果证明仅 1180 可工作。
- **多账号隔离未验证**。只用了一个获准账号，没有使用设备上的其他业务或 QA 账号。未测切换、禁用、同名重建、跨实例预览、首次并发部署或平台注销后的所有旧连接。退出工作台只释放对应授权，连接按 15 秒周期复核。同一浏览器的窗口共享同一分区，不能用来隔离不同用户。测试用独立临时浏览器。
- 未测 WebKit、移动端、VOS Desktop、模型、外部文件、SSH、升级中的任务、断电恢复。测试证书为进程启动时生成，有效期 7 天，仅用于本轮验证。

## 401 与 1180 补查

本地 Pi main 8c09363805，排查开始时工作树干净。tc35 只读检查时 Gateway p0.4 运行中，实例 p0.1 healthy。未升级、未使用账号、未通过外部隧道登录。以下浏览器实验仅验证 Cookie 行为。

### Service Worker 注册

Gateway 的 workspace 在 sessions.active 找不到有效授权时返回 401，平台复核失败则返回 403。授权 Cookie 使用随机名称、Secure、HttpOnly、SameSite=None、Partitioned 和 Path=/。当前平台使用设备 IP，工作台使用 roam-p0.test，两者跨站。独立窗口也把表单提交给 work iframe，仍然跨站。

Windows Chrome 159.0.8154.113，Playwright 每组使用新上下文。用本地 HTTPS 测试页将测试域名解析到回环地址，仅信任临时证书的公钥指纹。在工作台来源设置上述属性的测试 Cookie，303 回到根页面。先 fetch("/sw.js")，再 navigator.serviceWorker.register("/sw.js")。服务端禁用缓存，按 Sec-Fetch-Dest 区分请求，有测试 Cookie 返回空脚本和 200，否则返回 401。

| 顶层页面 → 工作台 | 分区 Cookie | 普通请求 | 注册请求 |
| --- | --- | --- | --- |
| vos.test → roam.test | 是 | 有 Cookie | 无 Cookie，401 |
| vos.test → pi.vos.test | 是 | 有 Cookie | 有 Cookie，注册成功 |
| roam.test 顶层直接打开 | 是 | 有 Cookie | 有 Cookie，注册成功 |
| vos.test → pi.vos.test 或 roam.test | 否，仅作对照 | 有 Cookie | 有 Cookie，注册成功 |

跨站嵌入和分区 Cookie 的组合足以复现实机现象。对照组依赖测试浏览器的第三方 Cookie 设置。保留分区和鉴权，不匿名放行脚本。顶层对照在顶层创建 Cookie，不能证明已有 iframe 授权可以跨分区复用。实机仍需在两个入口分别核对注册、更新、离线恢复与退出后缓存访问。

### 默认远程入口

tc35 的 frpc 容器配置为 HTTP 代理，经 http2https 到 1180，customDomains 为三个固定名称，无通配符，locations 限定一个非根路径。Traefik 的 nas.yml 匹配这三个 Host，转发时去掉第一段路径。Vi Roam 的两条应用路由仅匹配 /app/com.ictrek.vi-roam 入口，Gateway 还绑定了固定的平台和工作台 Host。直接向设备 IP 的 HTTPS 1180 匿名 GET，应用入口返回 200，/sw.js 和 /chord 均返回 404。普通 GET 未测试 WebSocket Upgrade。上述配置和局域网结果不能代表外部隧道端到端实测。

当前路径转发无法直接承载原生根路径。优先验证平台能否为平台页与每个实例分配同站、不同源的 HTTPS 主机名，在同一个 1180 入口按 Host 将实例整个根路径交给 Gateway，包括 /_pilot/start、/sw.js 和 /chord 的 Upgrade。需核实外部 DNS、证书、隧道保留 Host、平台凭据仅限平台主机、跨源请求校验，以及 Gateway 的 Origin、OIDC 回调和嵌入白名单。若外层仍有跨站祖先框架，需按实际完整框架树重测。未取得真实远程入口前保持未验收。

## 建议评审

优先确认平台能否在同一 1180 入口为每实例提供独立可信主机名，并同时转发根路径、WebSocket 和 Service Worker。此方案保留上游行为，需要平台管理域名、证书和远程路由。仅加路径前缀不能隔离浏览器存储。若平台无法提供分源入口，可评审独立可信中继与 Pi 的 relays 扩展，需另外解决令牌交接、离线资源、预览分源和连接撤销。当前双端口仅保留作对照验证。

子项目自动创建优先争取平台提供仅管理本应用模板和实例的能力。若仍需全局管理权限，应单独评审运维服务的权限和审计，继续隔离用户实例。个人 Home 现为项目专用 Docker 卷，正式版需验证 VOS 存储配额、迁移和回收。

## 复现候选

在已核实的 ARM64 构建机、专用构建副本中执行，使用 Go 1.26、Docker Compose 和 PyYAML。先同步 ictrek.app 的 p0、plugins/vos-frame、scripts、src。准备 vi-roam-base:41f231fa7bc9，对应本次 P0-A 镜像。OWNER_DIGEST 取已批准测试账号在本设备的稳定 sub 的 SHA-256 小写十六进制值，避免放入源代码。不可把已有卷转给另一个账号。

```sh
: "${LAN_IP:?set the VOS LAN IPv4 address}"
export LAN_IP ROAM_DNS=roam-p0.test
: "${OWNER_DIGEST:?set the bound user digest}"
export OWNER_DIGEST
python3 ../../tools/publish/check_permissions.py src/manifest.yml
docker build -t vi-roam:0.1.0-p0.1 p0/instance
(
  cd p0/gateway
  mkdir -p run
  go test -race main.go main_test.go
  CGO_ENABLED=0 go build -o gateway main.go
  docker build -t vi-roam-gateway:0.1.0-p0.4 .
)
scripts/package.sh 0.1.0-p0.4 0.1.0-p0.1
```

以上版本用于说明本次构建输入，已有安装时不要覆盖正在使用的标签。首次安装后，管理员核对 projects/list 为空，再通过 projects/deploy_async 指定 app_id、project_name=vi-roam-instance、compose_project_name 为 vr- 加摘要前 24 位、env_vars 为空对象。等待 healthy 后仅首次运行 scripts/install-frame.sh。升级后先检查插件是否已恢复。禁止为重试而卸载、移除项目或清理数据。
