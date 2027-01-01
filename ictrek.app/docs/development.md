# Vi Roam 开发与联调

本页区分独立开发和平台联调。P0-A、P0-B 沿用[原交接](p0-handoff.md)的环境名称，当前实施顺序见[交付计划](delivery.md)。[试点](../README.md)使用临时信任配置，只用于排查已有候选。正式验收须使用[普通浏览器与官方信任流程](testing.md)。

## 选择环境

| 改动 | 快速验证 | 交付前验证 |
|---|---|---|
| 原生界面、独立插件、终端与文件编辑 | Mac Docker（当前使用 Colima）或独立 Linux 开发机 | Linux 回归和 VOS 实际页面 |
| 独立模型端点、工具调用 | 容器连接真实模型 | 真实编程任务 |
| Fastpath、独立窗口登录、个人实例、存储授权 | 安装或升级 VOS 候选包 | 真实账号、权限与持久化 |
| V-Scheduler 个人授权和模型目录 | 已安装的 Vi Roam 与真实 V-Scheduler 联调 | 权限变化、撤销、离线模型调用 |

## P0-A 独立开发

Vi Roam 的非 VOS 功能允许在 Mac 通过 Docker 构建开发镜像、运行和调试。此例外仅适用于本项目，不覆盖正式镜像、候选安装包、平台验收或发布。独立 Linux 开发机与 VOS 验收设备分开。

两端共用开发 Dockerfile、Compose 配置和脚本，优先使用原生架构，确有挂载或架构差异时才增加覆盖配置。默认只启动一个从 fork 构建的 Pi Roam 实例，使用上游原生登录和独立测试数据。支持挂载开发插件，优先用 pi-roam apply 验证插件改动。无需为页面调试启动整套 Gateway。

### 启动与登录

使用 Docker Engine、BuildKit 和 Compose v2.20.2 以上版本。Mac 先启动 Colima，Linux 使用本机 Docker。首次构建需要联网下载基础镜像、npm 和 Cargo 依赖。从 VAI 根目录进入 fork 的开发目录。

```sh
cd apps/pi/ictrek.app/dev
./dev start
./dev status
./dev login
```

登录命令向运行中的 Pi Roam 申请仅一次有效、10 分钟过期的原生所有者链接，交给 Mac 的 open 或 Linux 的 xdg-open。只在自己的图形桌面执行，不开 shell 跟踪，不复制或分享链接。登录后用同一浏览器打开 [Coding](http://127.0.0.1:43127/?app=pi.coding.app)，可跳过首页的模型选择。新浏览器或退出后重新执行登录命令。

当前验收卷中展开 Project，点 P0-A，使用 Add a view 打开 Terminals 或 Files。新卷用 More to make → New project… → Choose，输入 /home/node/work，选 Use，再点 Make。上游首条消息需要模型，未配置时不能用输入框创建会话。无模型的验收方式见[验证记录](p0-a-validation.md)。

### 服务健康但看不到工作台

- 看到 Signed out 时，执行 ./dev login。健康检查只确认服务可达。自动化验收的登录状态留在隔离浏览器中，日常浏览器需要单独登录。
- 如果登录后看到 Pick a model provider，在打开登录链接的同一浏览器配置中访问上面的 Coding 地址。保持使用 127.0.0.1，不要切换到 localhost、隐私窗口或其他浏览器。
- 看到空白消息框时，展开侧栏的 Project 并选择 P0-A。P0-A 使用上游 Pi Roam 原生界面，未接入 VOS。多标签回归使用的临时入口已在验收后移除。

### 日常命令

```sh
./dev logs     # 跟踪容器启动信息和标准错误，Ctrl-C 退出
./dev apply    # 同步并热更新开发插件
./dev update   # 按当前本地源码重建镜像，强制换容器并保留卷
./dev stop     # 删除容器和网络，保留卷
./dev start    # 构建并启动，等待健康检查
```

首次启动复制上游 examples/hello 到本目录下被 Git 忽略的 plugin/。它作为只读源挂载，启动和 apply 时由容器内 node 用户复制到实例插件目录的 local-dev 子目录，覆盖该子目录。只在宿主机 plugin/ 中编辑，勿放密钥或不可信代码。以项目菜单 New… → Counter Hello 打开计数器。修改 plugin/messages.ts 中英文按钮的 +1 文案，执行 apply，检查原页面按钮变化和计数保留。恢复文案后再 apply。基础代码变更用 update。示例副本不会随源码更新自动覆盖。

### 数据与网络

Compose 项目 vi-roam-dev 的具名卷 vi-roam-dev_home 保存 /home/node，包括配置、会话和 work。禁止在保留数据时使用 down -v。容器不挂载宿主 Home、工作仓库或 Docker 套接字。使用前台 server，启动时丢弃包含登录链接的标准输出，保留标准错误。重启通过 Compose 操作。终端进程随容器结束。

宿主仅发布 127.0.0.1:43127。Chord 对本地请求同时检查连接地址和 Host，容器内的 forward.mjs 从 43128 原样转发 TCP 到 127.0.0.1:43127，兼容 WebSocket。保持默认独立网络，不接入其他容器，不对外转发。遇到端口冲突先检查本机监听者，仅改宿主端口会使原生链接和 Host 校验失配。

## P0-B 平台联调

不搭建 Mock VOS，不为联调模拟模型服务。依赖平台的改动直接通过 VOS 安装或正常升级验证，保留配置和数据。真实服务不可用时标记未验证。正式构建、候选包和跨架构验收沿用远程主机工作流。

自动化测试按依赖选择运行环境。独立功能在 Docker 环境回归，平台流程用 Playwright 访问已安装的应用，覆盖首次授权、账号切换、文件权限、模型调用、重连和跨用户隔离。按[阶段验收计划](delivery.md)记录环境、版本、结果和未覆盖项。

## Magpie 模型同步

在运行中的开发容器旁，从 ictrek.app/dev 执行 `./apply-model-sync`。它只把 [ictrek.model-sync](../plugins/model-sync/README.md) 的运行文件复制到原卷的独立插件目录，检查后热加载。已有示例插件和挂载保持不变。更改插件源码后重新执行。保留卷时无需重复安装。

1. 以机器所有者打开 [Coding](http://127.0.0.1:43127/?app=pi.coding.app)，进入 Settings → Global → Model sync。点 Check endpoints 查看状态。
2. 核对兼容端点后点 Preview public catalog，仅匿名 GET 原地址下的 /models。预览有效期 5 分钟。按完整 ID 勾选新增或更新项，注意 auto 和 group 路由可能切换实际后端。同名模型在原生选择器中可能难以区分，可先在同步预览中核对 ID。
3. 仅在确认通过普通表单配置、没有隐藏 JSON 扩展时勾选确认。需要后台更新时勾选 Automatically update selected IDs every 6 hours，然后点 Apply selected。每次提交都会替换本插件的选择和周期设置。服务端先执行一次。关闭页面后计划继续。
4. 再点 Check endpoints 核对结果和 UTC 时间。在 Session defaults → Model 查看列表，无需选择。Sync now 提前执行，Pause 暂停，重新预览并确认可恢复。Unbind 清除跟踪记录，保留所有原生模型和登录。需要移除已导入项时在原生设置中逐项处理。

本版仅支持 [设计补记](compatible-model-sync.md#9-p0-a-实施补记2026-12-27) 中的本机公开目录。解析地址或配置版本变化、登录失效、目录需要凭据时先核查，不自动换地址或使用推理密钥。原生选择器可搜索 ID，但使用模糊匹配，workbuddy 和 workbuddy-ai 的同名项可能同时出现。无法区分时不要凭顺序选择。公开目录不代表个人可用额度或权限。
