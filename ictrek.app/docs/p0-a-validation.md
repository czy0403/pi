# Vi Roam P0-A 本机验证记录

2026-12-27，Mac Apple Silicon，Docker 上下文 colima，Linux ARM64，Compose 5.8.1，Chrome 159.0.8154.113（Playwright 独立配置）。[开发命令](development.md)

fork 起点 f6641c6e84，包含 1059cc1a5c。开始时工作树干净，验证时仅 ictrek.app 下有未提交的开发配置和文档。镜像 vi-roam:dev，ID 前缀 2b6b289e46f0。Pi Roam 1.12.0，Node 26.15.1，Rust 1.100.1。

| 项目 | 结果与证据 |
|---|---|
| 构建与源码 | 通过。npm ci --ignore-scripts、hydrate:model-data、build:offline，按上游 source 条件运行 fork 的 apps/roam/src/bin.ts。pi-env 由 cargo build --locked 编译。镜像与本地的 package-lock.json 和 Cargo.lock 哈希分别一致（ec717e40、93226524 开头）。上游源码和锁文件零修改。npm run check 通过。 |
| 网络与登录 | 通过。Compose 和 Mac lsof 均仅见 127.0.0.1:43127，错误 Host 返回 403。新浏览器显示 Signed out。原生 login --link 登录后可见 Node 所有者设置。另一次执行 ./dev login 时用临时启动器将 open 定向到隔离 Chrome，再次打开会话成功。未测试系统默认浏览器接管。 |
| 页面与插件 | 通过。Coding 页面选 This device 的 /home/node/work 创建 Project。插件列表显示 acme.hello 0.1.0 on。创建 Counter 后临时改动开发副本，apply 报 server 和 web reloaded。页面未刷新，按钮从 +1 变为 Create P0 session，点击后计数变为 1。恢复示例并再次 apply，点击 +1 后为 2。开发副本已与上游示例逐文件比对一致。 |
| 会话 | 通过。没有模型时首条消息无法创建会话。参照上游 recipes.md 的会话示例，临时给计数器添加 pi.sessions 依赖，在点击处理函数中以当前 person 为 by，在当前 workspace 调用 makeWorkspace 创建 SessionWorkspace，名称 P0-A，input 为空对象。未提交消息或配置模型。恢复插件后会话仍能打开。 |
| 终端与文件 | 通过。在会话的 Terminals 新建终端，pwd 为 /home/node/work。用 echo 写入 p0.txt，Files 显示 terminal-ok。终端执行 sed -i 's/terminal-ok/edited-in-roam/' p0.txt，cat 及重新打开的 Files 均显示 edited-in-roam。Files 用于预览，编辑通过 Web 终端完成。 |
| 保留卷重建 | 通过。update 将 d43c2183d45b 换为 715269aeab04，stop 后 start 为 06c0089ad6bc。三次文件 SHA-256 均为 98895cb481f4083323b40908b2e2b524411ea6e10459e51bd645253ee6f787c6。浏览器展开 Project 重新打开 P0-A，会话 ID 末段 d8a185e39533 一致，Files 读到修改后的 15 字节文件。status、logs 和健康检查正常。 |

## 调试问题和未验证项

早期两个构建共用标签，旧镜像启动时缺少转发且日志含一次性链接。已移除该容器，串行重建，最终版本不将该输出写入容器日志。开发命令应串行执行。

无已授权的真实模型，未验证模型调用、首条消息创建会话、对话内容恢复或工具推理。未模拟任何服务。未验证独立 Linux 主机、其他架构和浏览器。P0-B 未启动，候选包、Fastpath、OIDC、个人实例、账号和预览隔离、平台 WebSocket 重连及局域网与远程入口均待真实 VOS 验证。

## 2026-12-27 16:15 CST · Sync fork 后回归

本次沿用上面的 Mac、Colima ARM64、Chrome 159.0.8154.113 和开发卷。子仓 main 的 HEAD 为 `eb6e06e786cd0f0a9b2d9b6c1424f8f00de9dd9d`。重建前后工作树均为 dirty，只有已修改的 ictrek.app/docs/development.md、未跟踪的 ictrek.app/dev/ 和本记录。未改上游源码或锁文件。

在 ictrek.app/dev 串行执行一次 `./dev update`。Pi Roam 仍显示 1.12.0，故额外按文件验证版本。对 d4b5ef888d 到 HEAD 的 48 个变更文件计算 SHA-256，逐个与运行容器 /opt/pi 下的同路径文件比较，48/48 一致，覆盖 Coding、Widget、WorkspaceChanges 和 rc-scratch 配方。

| 对象 | 重建前 | 重建后 |
|---|---|---|
| vi-roam:dev 镜像 ID 前缀 | 2b6b289e46f0 | 41f231fa7bc9 |
| 容器 ID 前缀 | 06c0089ad6bc | f4a579a02700 |
| Home 卷 | vi-roam-dev_home | vi-roam-dev_home |
| 健康状态 | healthy | healthy |

### 浏览器与容器实测

- **原生登录与持久化通过。** 新 Chrome 配置先显示 Signed out，经原生一次性链接进入 Coding。展开原 Project，P0-A 的会话 ID 仍以 d8a185e39533 结尾。重建前后 p0.txt 的 SHA-256 与首轮记录完全相同。旧终端进程已结束，新建 Terminal 2，执行 pwd、cat p0.txt、uname -m 得到 /home/node/work、edited-in-roam 和 aarch64。删除测试项目后回到原会话，Files 仍显示原文和 15 字节。
- **插件加载与热更新通过。** acme.hello 0.1.0 状态为 on。仅临时修改已忽略的开发副本，在计数器中为指定测试项目创建空会话，注册 SessionParts 和 WorkspaceChanges。两次 ./dev apply 均报告 server 和 web reloaded。同一页面从 +1 切换到 P0 probe，恢复后探针菜单消失。开发副本已与上游示例逐文件比对一致，服务 PID 6 和启动时间未变。
- **Coding 多标签通过。** 在测试会话 Tabs-JpvR2I 中，临时侧栏入口使用 tabs: "each"，无参数时生成不同路由片段。连续三次从 + → P0 probe 打开，Chat、Test-1、Test-2、Test-3 同时存在，第三个显示 Piece Test-3，切回第一个显示 Piece Test-1。
- **HTML Widget 下载通过。** 在测试项目中新建 Widget，通过按钮调用 pi.download。原生确认框显示 p0-roam.txt 和 19 字节。确认前下载事件为 0，Cancel 后返回 false 且事件仍为 0。再次点击并 Save 后返回 true，Chrome 收到恰好一次下载，建议文件名一致，实际落盘内容与 Pi Roam eb6e06e786 加一个 LF 逐字节相同。使用隔离的浏览器临时下载目录。
- **工作区生命周期通过。** 仅对新建的 Dispose-JpvR2I（目录 /tmp/roam-p0.JpvR2I，项目 ID 末段 ac2fb0fba42c）操作。归档后从活动列表移至 Archive，恢复后重新打开原子会话 Tabs-JpvR2I（ID 末段 ac9e11ba7772）。核对项目 ID 和删除确认框名称后删除，项目从列表消失。回调只记录包含该项目 ID 的批次，依次收到 archived、restored、removed，前两批同时包含子会话，最后一批包含项目。未单独记录子会话删除通知。

### 自动化补测与边界

使用同一新镜像启动无网络、无开发卷的一次性测试容器，在 /opt/pi/apps/roam 通过上游 npm test 运行 test/things/workspace-changes.test.ts、test/things/removal.test.ts、plugins/html-widgets/test/bridge-message.test.ts 和 plugins/html-widgets/test/frame.test.ts。40 项通过，0 失败。浏览器验证使用实际开发服务。未运行完整测试集，未单独目测 rc-scratch 图标。未调用或模拟模型，未连接 VOS，P0-B 保持未验证。

## Magpie 自动同步

2026-12-27，Mac Colima ARM64，子仓 9d2253400b，开始时已有 architecture.md 修改及未跟踪的 compatible-model-sync.md。开发镜像 41f231fa7bc9，Pi Roam 1.12.0。没有重建、重启、改动上游或锁文件。插件通过独立目录热加载，最终运行文件与本地 SHA-256 一致。

- **只读预览**。隔离 Chrome 通过原生所有者登录。Global 中有一个符合要求的表单端点，http://host.docker.internal:3425/v1、openai-completions、stored、signedIn、1 个手动模型、0 个覆盖、0 个提供商头。Session defaults 显示 Choose a model。匿名 GET 发现 11 个 ID。所有者确认普通表单及动态对话路由。
- **写入**。原 auto/deepseek-v4.1-flash 整项保留。导入 auto/hy4.1-flash、group/kimi-flash、workbuddy/deepseek-v4.1-flash、workbuddy-ai/hy4.1-flash、workbuddy-ai/deepseek-v4.1-flash、workbuddy-ai/kimi-k3.2-flash。4 个 codex 路由只声明 /v1/responses，跳过。10:28:05 UTC 服务端报告 Updated。写入返回值及原对象读回均通过与预期配置的深比较，登录仍正常。只允许版本和追加的 6 条变化。没有读取或比对密钥。
- **选择器**。Chrome 中 Session defaults → Model 的原端点列出 7 项，DeepSeek 3 项、Hy 2 项、Kimi 2 项。未点击选择，默认仍为 Choose a model。按 ID 搜索可缩小范围，但 workbuddy/deepseek-v4.1-flash 仍匹配两个同名项。插件预览按完整 ID 显示 1 Manual、6 Unchanged、4 Skipped。原生列表按 ID 校验全部 7 项。
- **自动与幂等**。10:28:25 UTC 再同步返回 No changes。仅为测试将间隔临时改为 30 秒，10:29:14 同步后计划 10:29:44。离开页面，提前热加载回正式的 6 小时间隔。后台 10:29:45 自动执行并计划 16:29:45。最终代码再点 Sync now 后关闭页面，10:31:05 再次 No changes，下一轮 16:31:05 UTC。没有等待完整 6 小时。调度和目录读取均在服务端。
- **回归**。npm run check、插件 tsc --customConditions source、Biome 通过。无网络无用户卷容器运行 node --test，6 项通过。plugin check 仅提示连字符在工具名中变为下划线，本插件不提供工具。acme.hello 和 ictrek.model-sync 均 on。原 Project、Counter、P0-A 可见，vi-roam-dev_home 不变，127.0.0.1:43127 返回 200，容器 healthy。
- **未验证**。未发送推理、未检查密钥内容或网关凭据身份，无法凭目录确定实际可调用范围。未在真实端点制造目录变更、故障、撤权、并发编辑、文件托管或中断，不覆盖整机重启、其他架构或 VOS。字段更新、删除保护、异常目录仅用离线数据测试。

### 同步后原生推理补验

2026-12-27 18:36 CST，用户授权一次最小推理。在 Coding 新建无项目会话，搜索完整 ID，检查原生选项的 data-providers-model 和 aria-selected，确认选择新增的 `workbuddy-ai/deepseek-v4.1-flash`。发送一次 `Reply only: OK. No tools.`，收到一条原生回答 `OK`。回答后再次打开选择器，7 个 ID 中仅该 ID 选中，原手动项 `auto/deepseek-v4.1-flash` 未选中。

全程未重新登录提供商、读取密钥或修改连接。原端点仍为 stored、signedIn，7 个模型、0 个覆盖、0 个提供商头。全局 Session defaults 仍显示 Choose a model。保留测试会话。此次验证通过原登录和原生推理链路成功调用了该新增模型，未比对密钥内容、网关侧凭据标识或测试其他模型。

### 重建端点后的推理档位补验

2026-12-27 18:52 CST，用户重建端点后已选 3 个模型。热加载 ictrek.model-sync 0.2.0，保留原勾选与 6 小时计划。预览仅有 3 条 levels 差异。执行一次 Sync now，返回 Updated、3 listed、verified，登录仍为 stored、signedIn。再次只读预览，3 项均为 Unchanged。未勾选的 4 条 Workbuddy 路由只核对目录，4 条 Responses 路由仍跳过。

在隔离 Chrome 的 Coding 新会话输入页按完整模型 ID 核对原生选中项，逐一展开 Thinking level。auto/deepseek-v4.1-flash 显示 off、low、high、max，选中 max 后按钮同步显示 max，随后恢复 high。auto/hy4.1-flash 只有 high。group/kimi-flash 显示 low、medium、high、xhigh、max。未发送消息或验证网关实际执行的推理强度。隔离 Docker 运行目录、合并及 SQLite 旧表升级测试共 10 项通过。
