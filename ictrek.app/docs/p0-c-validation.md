# P0-C 同端口分源可行性

**结论**　tc35 已通过 HTTPS 1180 单用户在线工作台实测。普通浏览器自动寻址、信任证书、VOS 双账号授权和真实远程入口尚未验收。跨站 Service Worker 注册仍返回 401。下文先记录最新部署，再保留早期实验和设计依据。

## tc35 单端口升级实测

2026-12-28，Pi main 8c09363805，工作树含未提交的 ictrek.app 改动。VOS arm-cpu 通过 upload_app 和 upgrade_async 从 0.1.0-p0.4 正常升级至 0.1.0-p0.5，任务 Completed，详情 installed。原项目仍只有一个，deployed，容器 healthy，网络模式 none。Home、桥接卷名称与升级前相同，原嵌入插件仍在。无应用数据库迁移，未重装、清理或重建项目。

- ARM64 网关 vi-roam-gateway:0.1.0-p0.5（0abe02463b62），实例 vi-roam:0.1.0-p0.5（ba106baa4cf5）。实例沿用 vi-roam-base:41f231fa7bc9，桥接层命中缓存，与 p0.1 同镜像内容。未推送。归档 vi-roam_0.1.0-p0.5_pull.tar 的 SHA-256 为 9e897b938ed1568f034224fe34c9614b10b00257c6b9fdbd7abc884610e73bae。
- 复建时使用新的候选版本和同一绑定。沿用 [P0-B 构建流程](p0-b-validation.md#复现候选)，在 p0/gateway 运行 go vet、go test -race 和 CGO_ENABLED=0 go build -trimpath -o gateway main.go，构建两张同版本镜像后运行 bash scripts/package.sh "$version" "$version"。保留现有子项目，不重复部署。5 项 Go 测试、go vet、权限与 Compose 检查通过。全仓 npm run check 在一次性无网络容器内使用本地跟踪文件副本和临时 Git 索引重跑通过。
- 实际使用 Docker 标签注册 TCP HostSNI 精确规则。tc35 Traefik 使用宿主网络，Docker 提供当前容器地址，无需静态文件写死 IP。网关只在容器内监听 8443 和 8080，宿主未发布端口。设备仅 1180 对外提供此应用，原 43129 已关闭。试点使用内存临时证书，启动脚本经 SSH 核对两个公钥。如需外部证书，另行只读挂载 tls.crt 和 tls.key 给网关，设置 ROAM_TLS_DIR，后续握手重新读取。未在设备切换正式证书。
- Chrome 159 临时配置将 roam-p0.test 指向 tc35，仅对测试公钥设置例外。内嵌页连接检查 204、授权交换 200、换票 303，工作台显示 Coding 和 Node，/chord 收到回包。主动中断页面侧 WebSocket 后 signed-in 返回 200，第二条连接收到新回包。独立窗口另行授权后也显示 Coding 并收到 WebSocket 回包。退出 204，原上下文复访 401。匿名访问根页、/sw.js、/chord 均 401，域名和 Host 不匹配返回 421。
- 平台仍为 IP，工作台仍为测试域名。嵌入页注册 /sw.js 返回 401，未开放匿名访问。未验证真实模型、忙碌任务连续性、断外网冷启动或多个真实账号。旧章节中“未安装”及“双端口”记录仅指当时的实验。

## 证据范围

Pi main 8c09363805。开始时已有 P0-B 报告和交接文档改动。tc35 只读检查时平台后端 1.1.0-20261226.2.g5cf116e6，Traefik 3.6.10，Gateway p0.4，实例 p0.1 healthy。未更改部署、签发设备证书或运行平台写接口。

Windows Chrome 159.0.8154.113，Node 24，Playwright，Traefik 3.6.10 Windows amd64（校验官方发行包 SHA-256）。仅监听回环。两个测试后端模拟实例，使用合成页面和 WebSocket 回包，未加载实际 Pi 应用或登录 VOS。原版 [sw.js](../../apps/roam/src/web/public/sw.js) 直接从工作树读取。

### 复现与结果

1. 创建临时测试 CA，签两张不同密钥的 *.box.test 证书。Traefik 文件配置监听 127.0.0.1:1180，按精确 Host 分别路由 vos.box.test、a.box.test、b.box.test。Chrome 使用新配置，将这组域名映射到回环，其他域名返回找不到，禁用代理，仅允许这两张证书的公钥指纹。Node 另用测试 CA 和主机名校验实际证书。
2. 平台页设置仅本主机的测试 Cookie，嵌入两个工作台。各工作台设置独立 Secure、HttpOnly、Partitioned 的 __Host- Cookie，303 跳转至根页。页面引用 /_chord/web/base.lab.js 供原版缓存逻辑识别。后端拒绝缺失本实例 Cookie 或带平台测试 Cookie 的请求。测试 /start 仅生成假会话，不模拟身份授权。
3. 两个页面分别注册 /sw.js，检查缓存、同名 localStorage、父页和兄弟页访问、/chord 升级与消息。切换动态配置到第二张证书，重新建立 TLS 并验证新指纹。最后让浏览器完全离线，分别刷新顶层和内嵌工作台。

| 检查 | 实测 |
| --- | --- |
| 外部域名不可解析、回环可达 | 三个站点可加载，两个工作台均完成注册和页面缓存 |
| 浏览器隔离 | 同名存储各自保留，读取父页和兄弟页 DOM 被拒绝，测试平台 Cookie 未进入工作台 |
| 路由及鉴权 | 未配置域名 404，新浏览器上下文匿名请求 /sw.js 返回 401，测试后端拒绝来源 A 连接 B 的 WebSocket |
| 实时通信与换证 | A、B 各收到自己的回包，Traefik 不重启换证，新 TLS 证书校验通过，A 重连成功。未验证长任务连续性 |
| 浏览器完全离线 | 顶层刷新由原版 Service Worker 返回缓存外壳，iframe 刷新报 ERR_INTERNET_DISCONNECTED。原版只为 destination=document 的页面导航提供回退。未证明缓存能恢复登录或运行任务 |

断外网但设备可达时，目标是浏览器直接访问局域网设备。浏览器和设备完全断开时，只有缓存可用，不能依靠它重新授权。退出后缓存能否泄露个人内容需单独验收。

## VOS 现有能力与缺口

- tc35 的 1180 证书由设备 VOS TLS 根 CA 签发，覆盖 localhost、m112、m112.local 和 IP，无工作台通配名。本机 m112.local 解析为 192.168.1.35，pi-a.m112.local 却得到代理虚拟地址 198.18.0.247。设备上 53 端口只观察到回环监听。不能依赖 .local 自动解析任意子域。
- 挂载源码 components/vos-platform-backend/src/domain/system/certificate 下的 san.rs 支持最左侧通配符，watcher.rs 与 service.rs 检查名称、IP、到期和 CA 变化，写入 Traefik 动态配置。默认提前 30 天重签、最多 100 条名称。POST /v1000/system/certificate/sans/set 全量替换附加名称，需平台管理权限。应由平台统一合并保留原有配置，应用不得自行覆盖。签发证书不会生成 DNS 记录，也不会让新客户端信任私有 CA。
- tc35 旧 FRP 配置按固定域名和路径转发。挂载源码 components/vos-console/backend/src/device/service_http.rs 中的新版路径保留 Host、支持 WebSocket，经授权服务会话转发至内部 1182。gateway.rs 的设备识别仅接收单级设备标签，session_cookie.rs 配置了 Cookie Domain。需确认实际部署、域范围和实例到设备的映射。不能将服务代理读取 ACME 证书的能力视为设备已支持公网自动签发。

## 推荐的自动管理流程

1. 平台给每台设备分配受控域，例如 d7.example.com。平台和工作台分别使用 vos.d7.example.com、p-随机实例标识.d7.example.com。每实例持久绑定，不使用用户名，删除后不将旧名分配给其他人。预览另设独立来源。通配证书只覆盖一层。DNS 可以通配，业务路由必须按已授权清单匹配，未知名称拒绝，禁止回落到平台 API。
2. 局域网 DNS 将这些名称指向设备内网地址，随 DHCP 地址变化更新。由路由器或受管网络向客户端提供本地解析，外网断开后新客户端仍可解析。额外验证代理、加密 DNS 和路由器防重绑定规则。只有设备 IP 且没有可用的本地解析时，保留平台诊断页，禁止回退到同源执行插件。
3. 受管离线网络可以预先分发平台根证书，复用 VOS 通配名称和自动重签。普通个人设备优先用受控公共域名和 [ACME DNS-01](https://letsencrypt.org/docs/challenge-types/) 签发，设备本地生成密钥，平台代理限定范围的 DNS 验证。平台需要新增设备叶证书安装和轮换通道，避免现有 watcher 覆盖。禁止下发全局通配私钥。公网证书允许在有效期内断外网运行，长期离线无法保证自动续期。首次完全离线且客户端未预置信任时，无法保证零配置 HTTPS。
4. 外网由 Console 验证用户、设备及实例归属，再转发完整根路径和 WebSocket。可采用独立的远程域名与证书，避免共享设备私钥。不同域名或端口需要重新授权，不假设缓存或登录态可迁移。局域网对外仍只需 1180，内部 1182 不作为用户入口。若要求远程流量也必须物理经过 1180，需另验该链路。
5. 平台入口和实例入口均用可信域名。Gateway 依据已登记来源验证 Host、Origin、一次性票据和目标实例，精确限制嵌入来源。平台凭据仅限平台主机，代理双向过滤 Cookie、Authorization 与 Set-Cookie，拒绝父域写入。保护同站跨源写接口，撤权时断开连接。现有 P0-B 固定 Host、单用户绑定、非网关 Cookie 透传均需调整。实例继续只接 Unix 套接字。

## 仅修改 ictrek.app 的局域网复验

**端口复用成立，当前 tc35 不满足普通浏览器零配置。** 此处的零配置包括首次访问无需忽略证书告警、不改 hosts、不安装根证书、不使用定制浏览器启动参数。局域网管理员预先配置 DNS 和可信证书属于有条件部署。

### 两组独立实验

- 普通 Chrome 159 新上下文不加解析映射、代理例外或证书例外。访问 192.168.1.35:1180 和 m112.local:1180 均报 ERR_CERT_AUTHORITY_INVALID。pi-a.m112.local:1180 和 roam-p0.test:1180 均报 ERR_CONNECTION_CLOSED。设备侧检查 1180 当前证书不匹配 pi-a.m112.local。两个测试域名还未部署到 1180，不能由此判断工作台后端故障。
- 回环实验改用独立证书。Traefik 继续为 vos.box.test 终止 HTTPS，按精确 HostSNI 将 a.box.test 和 b.box.test 原样转交两个测试后端处理 TLS。测试工作台证书为 *.box.test，仅用于实验，正式证书须限定在工作台专属子域，不能覆盖平台。临时 DNS 映射和证书指纹例外只用于此组。两页注册原版 Service Worker、存储隔离、WebSocket 收发、跨实例连接拒绝和匿名脚本拒绝均通过。仅替换后端证书，Node 按测试 CA 重新校验主机名和新指纹，Chrome 重连成功。完全离线 iframe 仍失败。此组未验证真实账号或公众信任。

### 应用能承担的工作

挂载规范 specs/docs/design/vos-app-spec/gateway.md 第 3 节允许应用提交 traefik.yml。后端 worker/activities/register_routes_from_install_path.rs 读取渲染结果，domain/app/backend/route_registrar.rs 写入动态配置目录。tc35 的 web 入口为 1180，启用了文件和 Docker 两种配置来源。可用 [Traefik TCP TLS 透传](https://doc.traefik.io/traefik/reference/routing-configuration/tcp/tls/) 让应用自己保管工作台私钥，无需平台修改默认证书。尚未安装候选包验证该设备的实际注册结果。

1. scripts/package.sh 目前限制 .test，写死平台 IP、工作台 43129，归档清单没有 traefik.yml。改为由部署配置提供已批准的平台和实例域名，生成 web 入口上的专属 TCP 路由。src/docker-compose.yml 移除宿主机 43129 映射，保留容器内 TLS 监听和现有平台入口。限定专属域名，不得匹配所有 TLS 流量。
2. p0/gateway/main.go 改用持久化的受信任证书和轮换机制，取消每次启动生成七天自签证书。校验 TLS 主机名与 HTTP Host 一致，按实例授权，拒绝未登记名称。私钥仅给 Gateway，不放进安装包或用户容器。域名白名单同步到入口、回调、嵌入插件和实例 public-host。沿用前述凭据隔离要求。
3. 从 IP 进入 VOS 再嵌入域名工作台仍是跨站。要保持原生内嵌行为，应从同站的可信平台域名进入。若只能保留 IP 入口，可评审真正的顶层窗口重新换票。当前独立窗口仍嵌套 iframe，且顶层方案不能消除平台自身的证书告警。

### 最小平台配合

已有受控域名、局域网解析和受信任证书时，可以由管理员配置基础设施，不必改平台源码。要把这些前提变为安装时自动提供的能力，建议复用现有安装流程补齐两项。

1. 平台分配稳定的设备域名和受限应用子域，向应用提供正式入口和允许使用的域名。随设备地址更新本地 DNS，或对接路由器和现有 DNS。平台页面也要通过该可信名称访问。仅在设备上启动 DNS 服务不会自动改变客户端使用的解析器。
2. 为平台入口安装和轮换普通浏览器信任的叶证书，保留现有私有 CA 作为受管环境选项。若工作台自管证书，平台只需提供限定该应用域的验证授权或委派，应用自行续期。若平台统一签发，可直接用 HTTP Host 路由，无需应用持有平台私钥。不得向应用授予全局 DNS 或证书管理权。

上述工作可由外部基础设施承担。若要求在任意网络首次完全离线、没有预置信任和可用本地解析时也自动成功，仅修改 VOS 仍无法保证。此局域网方案无需先修改远程 Console。

## 实机放行条件

先在受控测试域完成局域网解析与普通浏览器信任，再通过候选包验证实际 VOS 登录、两个实例、原生 /chord、撤权、预览隔离、证书轮换和旧缓存。断外网后用全新浏览器复测，避免命中 DNS 或页面缓存。最后用外部网络从真实 Console 入口复测。所有阶段保留 Pi 上游零修改，未验收前保留现有试点。
