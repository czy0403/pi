# P0-D 局域网名称与顶层工作台

## p0.12 跟随平台登录状态

2026-12-29，tc35，ARM64 / arm-cpu，Pi 6d5ec2e639 加未提交的 ictrek.app 改动。VOS 从 0.1.0-p0.11 正常升级到 0.1.0-p0.12，任务 vos_platform-app_store_install-01MAZZ34DMXX0ACW0D9SK0AWPE 返回 Completed，installed、runtime_ready。网关与发现服务使用 vi-roam-gateway:0.1.0-p0.12（e826002dc151），实例沿用 vi-roam:0.1.0-p0.5（ba106baa4cf5）。原账号绑定、Home、桥接卷未变，实例恢复 healthy。候选包 vi-roam_0.1.0-p0.12_pull.tar 的 SHA-256 为 0b5864bd86f72526707bfae2d19376389a72b3f8d0c37416a9d1ace9823f9f71。比对旧包，仅版本、网关标签、应用访问令牌寿命和三份使用说明变化。

Go 1.26 的 go vet 和竞态测试通过，包括句柄失效、错账号、刷新令牌轮换以及退出与刷新并发。隔离容器使用本地源码和现有依赖执行 npm run check 通过。浏览器使用 Windows Chrome 159.0.8154.113，SSH 核对证书公钥指纹，保留默认第三方存储分区。参见[回归步骤](testing.md)与[会话管理](workspace-session.md)。

- 嵌入工作台连续运行 16 分钟，收到 32 次成功续期，其中 8 次轮换令牌。第 15、16 分钟受保护接口均返回 200。刷新内部工作台后页面正常，Service Worker 已接管，/chord 收到 19 个新回包，主动退出返回 204。
- 同时保持嵌入和独立窗口超过 5 分钟，合计 20 次续期、4 次令牌轮换。点击「退出工作台」返回 204，嵌入分区重新请求 /_chord/web/base 返回 401，独立窗口仍为 200。再退出 VOS，独立窗口失去访问权。
- 同浏览器其他 VOS 标签页退出时收到两个 leave 204，嵌入工作台移除，独立窗口资源请求 401。Chrome 可能保留失去访问权的标签页。同一浏览器实际换为临时普通账号，平台用户标识已切换，exchange 返回 403，没有创建工作台 iframe，直接请求原实例 /_chord/web/base 返回 401。两轮创建的临时账号均经 VOS 删除，返回 deleted 和 rbac_revoked。未改变实例所有者。
- 模拟退出通知丢失，拦截一个 leave，确认期间无 renew。保留的同分区页面在第 135 秒仍能访问，第 165 秒已失去工作台，重新请求 /_chord/web/base 返回 401。正常退出不需要等待这个超时。
- 验证范围为单设备单实例。未覆盖 VOS 平台自身登录令牌的完整小时级生命周期、多个独立用户实例、移动客户端和远程入口。退出不清空前端缓存。

## p0.11 嵌入注册和缓存隔离

2026-12-29，tc35，ARM64 / arm-cpu，Pi 6d5ec2e639 加未提交的 ictrek.app 改动。VOS 从 0.1.0-p0.10 正常升级到 0.1.0-p0.11，任务 01MAZWAQ0BX0QWFNES3GZJMJX6 完成。网关与发现服务使用 vi-roam-gateway:0.1.0-p0.11（1f064d796631），实例沿用 vi-roam:0.1.0-p0.5（ba106baa4cf5）。原账号、Home、桥接卷核对一致，实例恢复 healthy。候选包 vi-roam_0.1.0-p0.11_pull.tar 的 SHA-256 为 04998599bf15ca70dd086534d08a7bbb0c32c70f2bb81f674f6f053dffb4fc34。Go vet、竞态测试、Compose 校验通过。

网关内置的 sw.js 是 apps/roam/src/web/public/sw.js 的逐字节副本，SHA-256 为 5587a85ebd8560a92773ddb1b18d3347de434bea0dbbbed5a891d182aa06c496。升级实例时对照上游文件、实例文件和实例 HTTP 响应，审查变更后同步更新副本和 TestPublicWorker 中的摘要。仅精确 GET /sw.js 返回固定脚本，不代理匿名请求到实例。实测匿名脚本哈希一致，带参数、编码路径和 POST 返回 403，尾部斜线、根页面普通请求、/chord、/_chord/web/base、/tokens.css 和 manifest 返回 401。

使用 Windows Chrome 159.0.8154.113 临时配置及 SSH 核对的两个证书公钥指纹，真实 VOS 授权。复测须移除 Playwright 默认启动参数中禁用 ThirdPartyStoragePartitioning 的设置并核对实际命令行。禁用分区时曾复现嵌入 Worker 注册成功但预缓存和脚本请求 401，刷新空白。以下结果使用 Chrome 默认分区。

- 嵌入和独立窗口均注册、更新、激活并接管页面。嵌入刷新后 /chord 恢复收包。首次嵌入缓存 40 项，刷新后 41 项，其中 35 项位于 /_chord/web/，其余是页面外壳、样式与字体。仅阻断主脚本网络请求时，Worker 返回非空 200，网络请求计数为零。
- 在临时配置的嵌入分区写入无敏感信息的缓存标记。另一个同分区 iframe 可见，独立窗口不可见，随后删除标记。保留第二个 iframe，在入口点击退出，/leave 返回 204，主 iframe 被移除。第二个 iframe 的 /、/_chord/web/base、/chord 从 200 变为 401，新 WebSocket 被拒绝。独立窗口刷新后仍可收包。
- 已缓存的界面脚本在撤权后仍能从本地读取。检查 Cache Storage 的请求路径未发现业务接口或用户文件，未验证不同账号共用同一配置、完整离线使用及手动放行证书后的注册行为。独立授权和嵌入授权分别撤销。共享设备使用临时浏览器配置。

## p0.10 默认嵌入与独立窗口

2026-12-29，tc35，ARM64 / arm-cpu，Pi 6d5ec2e639 加未提交的 ictrek.app 改动。VOS 从 0.1.0-p0.9 正常升级到 0.1.0-p0.10，任务 Completed，installed、runtime_ready。网关与发现服务使用 vi-roam-gateway:0.1.0-p0.10（5a40c06a9cd4），个人实例复用 vi-roam:0.1.0-p0.5（ba106baa4cf5）。原账号绑定、Home 和桥接卷保持不变，实例恢复 healthy。候选包 vi-roam_0.1.0-p0.10_pull.tar 的 SHA-256 为 533e18dda01dcd579f395ee10404dec62b331a5d59ff7cac3698b8ff3127b5c5。Go vet、竞态测试及 Compose 校验通过。

Windows 隔离 Chrome 159.0.8154.113，仅为设备和工作台指定 SSH 核对的公钥指纹。使用真实 VOS 授权进入，检查 pi.home.app、/chord 收包、页面内 fetch、注册、更新和 controller，分别刷新工作台 iframe 和独立页面。

| 模式 | 在线加载及刷新 | 页面请求 /sw.js | Service Worker |
| --- | --- | --- | --- |
| VOS 默认嵌入 | 正常，刷新后收到新回包 | 200 | 注册 401，刷新后仍未激活，页面未被接管 |
| 顶栏独立窗口 | 正常，刷新后收到新回包 | 200 | 注册和更新成功，已激活并接管页面 |

与 [P0-B 分区 Cookie 对照](p0-b-validation.md) 的跨站现象一致。保留网关鉴权和分区 Cookie。嵌入会话退出请求返回 204，iframe 已移除，独立窗口刷新后仍有 /chord 回包。无原生 Bearer 的手工 signed-in 请求在退出前后均返回 401，不能据此判断独立会话是否被撤销。本次未验收离线使用、手动放行证书后的 Service Worker 或其他浏览器。

## p0.7 和 p0.8 历史记录

2026-12-28，tc35，ARM64，Chrome 159.0.8154.113。Pi main 6d5ec2e639，工作区含未提交的 ictrek.app 改动。设备起始版本为 0.1.0-p0.6。通过 VOS upload_app 和 upgrade_async 依次升级至 p0.7、p0.8，均为 Completed，arm-cpu。未提交或推送。

## 访问

按 [测试说明](../README.md)打开隔离浏览器。VOS 仍在 https://192.168.1.35:1180/，工作台使用 https://m112-roam.local:1180/。两个入口均不要求 hosts、强制 DNS 映射或代理例外。

- 局域网发现进程只回答分配给本机的单个 IPv4 名称，使用 LAN 网卡和标准 mDNS 多播 UDP 5353，未新增对外 Web 端口。局域网必须允许多播。此原型绑定固定 IP，未实现多网卡切换、DHCP 地址变更和自动处理重名，分配时应检查冲突。主机网络仅供无挂载、无凭据、非特权的发现进程使用。个人实例保留 network_mode: none。
- 普通 Chrome 新配置无需 IP 映射即可找到设备。平台和工作台均报 ERR_CERT_AUTHORITY_INVALID。未更改 Windows 证书库或系统网络设置，未绕过告警输入凭据。隔离 Chrome 仅通过已信任的 SSH 核对两张证书的公钥指纹，未使用全局忽略证书参数。
- 主入口在点击时先开窗口，原 VOS 页进行授权，票据通过表单提交到新窗口。工作台是顶层文档，opener 为空，原页面保留撤权按钮。独立登录使用授权码和 PKCE，在当前顶层页面换票。未授权的根页面直接导航进入登录流程，脚本与 WebSocket 仍需授权。
- 真实工作台顶层注册 /sw.js 返回 200，已激活并接管页面，update() 成功。原版 Pi 未改动。跨站 iframe 旧路径已移除。授权与缓存是两件事，关闭个人设备上的测试会话后请退出整个临时浏览器。未验收离线编辑、断电恢复、跨账号复用、移动端或远程访问。

## p0.8 回归

从 VOS 和新浏览器直接进入均显示 Coding、Node。刷新建立第二条 /chord 连接并收到回包。原入口撤权返回 204，既有连接关闭，signed-in 返回 401。Chrome 可能保留工作台标签，页面重新检查身份后显示授权结束，点击重新登录并完成授权可恢复工作台与实时连接。重复授权时平台可能直接回调，无需再次点确认。Go 的 7 项网关测试及 1 项发现测试、竞态检查、go vet、隔离容器内全仓 npm run check 通过。

## 复建与核查

仅在新的受控构建目录及未使用的版本上执行。保留原账号绑定和子项目。需 Go 1.26、Docker Compose、PyYAML，按 P0-B 说明准备 OWNER_DIGEST。设备使用 LAN_IP=192.168.1.35 和 ROAM_DNS=m112-roam.local。

```sh
(cd p0/discovery && go vet ./... && go test -race ./... && CGO_ENABLED=0 go build -trimpath -o ../gateway/mdns .)
(cd p0/gateway && mkdir -p run && go vet main.go main_test.go && go test -race main.go main_test.go && CGO_ENABLED=0 go build -trimpath -o gateway main.go)
docker build --network=none -t "vi-roam-gateway:$version" p0/gateway
bash scripts/package.sh "$version" 0.1.0-p0.5
```

网关和发现进程共用 vi-roam-gateway:0.1.0-p0.8（adeaa8185f57），实例沿用 vi-roam:0.1.0-p0.5（ba106baa4cf5）。内部候选包 vi-roam_0.1.0-p0.8_pull.tar，SHA-256 为 52a1b0b27431dba6acfc3f22074c4e7c0d1929476943c263810e2bd42f6341ed。升级后等待原实例恢复 healthy，确认 Home 和桥接卷名称保持不变。无需重复部署或重新安装插件。
