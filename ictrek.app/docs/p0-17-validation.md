# p0.17 tc207 候选包升级与实机验收

2026-12-30 CST，tc207（ARM64，`arm-cpu`，宿主名 `E1001NX-0F43C4`，`device_id=0f43c5`，`192.168.1.207`，Jetson Orin NX 16 GB，VOS `1.1.0-20261226.2.g5cf116e6`，V-Scheduler `0.1.51`，Traefik `3.6.10`）。Pi HEAD `ec0cd6410b012495f6b058694e4446620230347c`，分支 `main` 领先 `origin/main` 两个提交；镜像优化涉及 6 个已修改文件和 3 个未跟踪文件，均未提交或推送。本次使用工作树候选验证，未修改上游 Pi 源码或依赖锁文件。

## 候选包与 VOS 升级

- 初次使用已有 `vi-roam-gateway:0.1.0-p0.99`（`197ab851eae1`）制作 `0.1.0-p0.100`：
  - 候选包 `vi-roam_0.1.0-p0.100_pull.tar`，SHA-256 `156689aac435dc1e5901335b4ce6a2b9ab8c5fc9f4afe4108b11f842e8f50aef`。
  - VOS `install_async` 任务 `vos_platform-app_store_install-01MB2VX5JTA2Z2YQ5D527Q4743` 为 `Completed`，但 Gateway 四个服务均以 255 重启，报 `exec /gateway|/provisioner|/egress|/mdns: no such file or directory`。
  - 根因是 Gateway 镜像使用 `FROM scratch`，而镜像内 ARM64 Go 二进制动态依赖 `/lib/ld-linux-aarch64.so.1` 和 `libc.so.6`。实例镜像 `650786a4e599` 未受影响；本次未创建个人实例。
- 使用当前工作树在 tc207 本地重新构建 Gateway，未推送：
  - `CGO_ENABLED=0 go build -trimpath` 构建 `gateway`、`mdns`、`egress`、`provisioner`，四个文件均为 `statically linked`。
  - 新镜像 `vi-roam-gateway:0.1.0-p0.101`，ID `sha256:014ab6f90191af6c192bea4d41ea8d47775e124e3beae68eaa9e22c8f05c88d6`，ARM64，`38,201,090` 字节。
  - 构建日志：`/home/czy/dev/build/vi-roam-candidate-p0.101/gateway-build.log`。
- 最终候选包 `0.1.0-p0.101`，复用已通过容器级验证的优化实例镜像：
  - 文件：`/home/czy/dev/build/vi-roam-candidate-p0.101/ictrek.app/vi-roam_0.1.0-p0.101_pull.tar`
  - SHA-256：`8224ae90d3188be3491b920caf1f8e08f42e15c05cab8f463702669e675d6411`
  - Profile：`arm-cpu`；架构：`arm64`。
  - Gateway 引用解析为 `vi-roam-gateway:0.1.0-p0.101`（`014ab6f90191`）。
  - 实例引用解析为 `vi-roam:0.1.0-p0.100`（`650786a4e599`，`972,105,936` 字节），即本次 972 MB 优化镜像。
  - 外层归档仅含 `app.tar.gz`；Compose、离线启动检查及镜像引用校验通过。
- VOS 正常升级，无卸载、无清卷、无强制降级：
  - 任务：`vos_platform-app_store_install-01MB2W33VMBR4HD7GTWBA74AMA`，`Completed`。
  - `installed_app_id`：`01MB2W33V5Q6KG7TFEQ1WZNJCJ`。
  - 升级前 `0.1.0-p0.100`，升级后 `0.1.0-p0.101`；最终状态 `installed`、`runtime_ready=true`、`last_error=null`。
  - Gateway、Provisioner、Egress、Discovery 均运行于 `vi-roam-gateway:0.1.0-p0.101`（`014ab6f90191`），重启次数均为 0。
  - 首次真实登录后按需创建个人实例 `vr-f81f12de873d156ef0c20039-roam-1`，运行 `vi-roam:0.1.0-p0.100`（`650786a4e599`），`healthy`，重启次数 0；容器环境 `VI_ROAM_VERSION=0.1.0-p0.101`。

## 真实浏览器登录与交互

- Windows Chrome `159.0.8154.113`，独立临时配置；启动前通过 SSH 实时核对 VOS 与工作台证书公钥指纹，仅以两个 SPKI 指纹放行，不修改系统证书、hosts、代理或全局 TLS 校验。验收后临时配置已删除。
- 登录链路：
  - 登录 tc207 真实 VOS，应用抽屉进入 Vi Roam → 工作台。
  - 入口页点击“使用 VOS 继续”，完成 Fastpath 确认授权，自动创建个人工作台并进入 `tc207-roam.local`。
  - 嵌入式工作台加载 Coding，无白屏、CSP 或资源加载失败。
  - 入口页“在独立窗口打开”正常创建顶层窗口并完成独立授权，Coding 和同一测试项目可见。
- 项目与工具：
  - 创建私有项目 `tc207-e2e-20261230`，工作位置 `~/work`。
  - 创建真实会话 `01a2c5c7-63d6-74c3-934c-c36a366ea07e`。
  - 终端连接 `This device · ~/work` 并运行命令，创建 `/home/node/work/tc207-e2e-20261230/result.txt`；内容 `tc207-roam-e2e-ok`，18 字节，`1000:1000`、权限 `644`。
  - Files 打开该文件，显示原文和 `text/plain` 类型。
  - 完整刷新工作台后，项目、会话历史、两轮回复、文件内容和终端标签恢复。
- 连接与设置：
  - 刷新期间 `/chord` 与终端 attach WebSocket 均重新建立，握手状态均为 `101 Switching Protocols`。
  - Pi Settings 与 Session defaults 可打开；V-Scheduler“模型与调用”“模型与上游”“资源与任务”可加载，导航与刷新交互正常。
  - 入口页“退出工作台”后恢复为可重新进入状态；再次使用 VOS 进入成功，项目、会话及个人数据仍在。
  - 嵌入桥接、终端/文件环境和 V-Scheduler 在实机链路中均可用，未观察到托管插件启动失败。
- 控制台观察：完整重载 iframe 时出现两条通用 `chord page: Object` 客户端错误；重载完成后无新增异常、失败请求或 WebSocket 错误，页面、会话和连接均恢复。

## 真实模型推理

- 模型：`v-scheduler/ollama-qa/qwen3.5:2b`，`Local · Tools · Vision · Thinking`，思考级别 `medium`。
- 入口正常创建管理员专属 Vi Roam 个人 Key，到期时间 `2027-03-30T07:06:48Z`；工作台同步到 2 个本地模型，未启用云端模型。
- 实际执行位置：tc207 本机 `E1001NX-0F43C4` 主节点（`192.168.1.207 · jetson-orin`）的 V-Scheduler Ollama 后端，镜像 `swr.cn-southwest-2.myhuaweicloud.com/ictrek/ollama_server:l4t_20261218`，容器 `healthy`、重启次数 0。
- 两轮实测：
  1. 15:08 CST，提示 `Reply only: OK. No tools.`；助手返回 `OK.`。Ollama 记录 `/v1/chat/completions` HTTP 200、`14.58s`；V-Scheduler 记录 `14,590 ms`、输入 3,564、输出 56 Token。
  2. 15:17 CST，提示 `Do not use tools. Repeat your exact previous assistant reply and append _2.`；助手返回 `OK. 2.`，保留了上一轮 `OK.` 上下文，但未严格遵循 `_2` 格式。Ollama 记录 HTTP 200、`5.97s`；V-Scheduler 记录 `5,971 ms`、输入 3,644、输出 202 Token。
- 第二轮期间浏览器收到 47 个 WebSocket 帧并最终显示回复；V-Scheduler 将请求标记为流式调用。
- V-Scheduler 用量页汇总：2/2 次请求上报 Token，输入 7,208、输出 258、总计 7,466，请求数 2，全部正常；模型明细为 `v-scheduler/ollama-qa/qwen3.5:2b` 2/2。
- Ollama 日志确认 `qwen3.5:2b` 已加载，并在上述两个时间点收到来自 V-Scheduler 的成功请求。

## 影响范围与未验证项

- 安装前 tc207 未安装 Vi Roam，也没有个人项目或实例，因此不存在既有 Vi Roam 数据可覆盖。本次只使用管理员账号，未创建其他测试账号，未修改其他用户配置。
- 持久变化：安装 Vi Roam；创建管理员个人实例、V-Scheduler 个人 Key、测试项目 `tc207-e2e-20261230`、会话和测试文件。测试项目和文件保留用于核查。
- tc207 仅新增本地候选标签和本地 Gateway 镜像，未推送镜像；未提交或推送代码，未操作 VAI 父仓，未写飞书或创建版本/Release。
- 未验证：VOS 公网默认远程入口、WebKit/移动端、16 分钟以上续期、多真实账号隔离、忙碌实例升级及整机重启恢复。
