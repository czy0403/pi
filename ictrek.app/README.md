# Vi Roam

**基于 Pi Roam 的个人 AI 编程工作台**。由 VIVIBIT 维护，计划作为免费可选应用在 VOS 商店提供。当前为内部候选，尚未正式上架。首版面向开发者与进阶用户，计划先支持可信局域网访问，公网远程访问延期。

## 文档导航

| 想了解什么 | 从这里开始 |
|---|---|
| 谁使用、首版交付什么 | [产品范围](docs/product.md) · [领域术语](docs/GLOSSARY.md) · [设备与浏览器](docs/hardware-compatibility.md) |
| 现在做到了什么 | [能力与证据](docs/capabilities.md) · [AMD64 候选](docs/p4-2-validation.md) · [ARM64 候选](docs/p4-2-arm-validation.md) |
| 如何设计与实现 | [架构](docs/architecture.md) · [决策](docs/adr/) · [设计规范](DESIGN.md) · [平台需求](docs/platform-requirements.md) |
| 下一步做什么 | [交付计划](docs/delivery.md) · [工作索引](docs/tasks/README.md) · [验收用例](docs/testing.md) |
| 如何维护和交付 | [开发联调](docs/development.md) · [预装工具](docs/tools.md) · [上游同步](docs/upstream-sync.md) · [合规](docs/compliance.md) · [发布](docs/release.md) |

可信入口、安装后断网首次使用、主应用升级期间的任务保护仍需验证。下文为早期指定设备的试点操作，保留用于复查历史行为。证书、账号绑定、网络设置和窗口续期以对应候选为限，不作为客户安装指南。

## 试点环境

开发调试仍在 `ictrek.app/dev` 执行 `./dev start`，保留源码和完整开发依赖。VOS 个人实例使用[独立的运行镜像](docs/release.md#个人实例镜像)，从 Pi 仓库根目录构建，保留用户终端的预装工具。旧的 `vi-roam-base` 和由开发镜像派生的工具镜像不再适用。

## 打开 tc35 测试工作台

在 VAI 根目录运行对应命令。需要已有的 tc35 SSH 身份、局域网访问和 Chrome。平台和工作台均通过 HTTPS 1180 访问。

Windows PowerShell

```powershell
.\apps\pi\ictrek.app\scripts\open-pilot.ps1
```

Mac

```sh
apps/pi/ictrek.app/scripts/open-pilot.sh
```

设备在局域网公布 m112-roam.local。脚本通过已信任的 SSH 连接读取设备和工作台证书的公钥指纹，启动临时 Chrome 配置，不设置域名映射或代理例外，不修改系统信任。测试浏览器仅用于本次联调，退出整个临时浏览器后删除临时配置。设备或 Gateway 重启后重新运行脚本。

使用本次绑定的 VOS 管理员账号登录，选择「工作台 → 使用 VOS 继续」。确认授权后，Pi 默认在 VOS 内加载。遇到证书告警时停止访问并核对试点配置。点击「退出工作台」可撤销嵌入会话。

从 p0.12 起，工作台跟随当前 VOS 账号自动续期。授权时的「90 天内不再询问」只影响平台是否显示确认弹窗。工作台不再每 15 分钟要求重新进入。

在登录入口或工作台顶栏选择「在独立窗口打开」，在原 VOS 页面完成授权。请保留原入口页，两个窗口通过它分别续期。点击「退出工作台」只退出嵌入会话。关闭独立窗口后，入口会在下一次检查时撤销该窗口的会话。直接打开未授权的工作台地址会返回 VOS 入口。

退出 VOS、切换账号、关闭或刷新原入口页会结束该入口管理的会话。浏览器可能保留已失效的独立标签页。电脑休眠、浏览器冻结后台页面或网络中断也可能导致续期失败，恢复后请从 VOS 重新进入。详细行为见[会话管理](docs/workspace-session.md)。

在 Chrome 默认存储分区下已验证两种模式的 Service Worker 注册与静态资源缓存。浏览器会保留页面外壳、插件脚本等前端资源。共享设备请使用上面的临时浏览器，结束测试时关闭整个临时浏览器。当前只绑定一个实例所有者，其他账号无法进入该实例。该试点未覆盖完整离线使用。后续多用户结果见 [p0.14 记录](docs/p0-14-validation.md)。不要存放生产数据或凭据。

## 使用模型

从嵌入工作台顶栏打开 V-Scheduler。确认连接后为当前用户创建有效期 90 天的 Vi Roam 个人 Key，实例内的插件、命令可能读取它。续期会先创建新 Key 并完成同步，再撤销旧 Key。到期前 7 天进入时提示。可从顶栏撤销，或跳过授权继续使用文件和终端。

进入 Coding → Settings → Global → V-Scheduler 查看状态、刷新目录或手动配置。使用本机调度器时地址留空。其他设备需填写 HTTPS 根地址和该设备的个人 Key。兼容端点选择 OpenAI compatible，填写 HTTPS 地址和单独授权的 Key，可选开启自动同步。兼容端点的多绑定支持见 [p0.13 补验](docs/p0-13-validation.md)。自动同步在进入工作台时和每 10 分钟执行。移除本地绑定不会撤销服务端 Key。

在 Session defaults 选择模型并核对完整 ID。优先选择标有 Local 和 Tools 的模型，位置或能力未知时先确认服务来源。原生选择器可能按名称排序。模型测试会实际请求推理。选择模型后可输入 JSON 调整显示名称、上下文长度、输出限制、视觉、工具调用和推理设置，例如 `{"contextWindow":32768,"maxTokens":2048}`。保存 `{}` 恢复默认。参数覆盖无法为模型增加本身不具备的能力。

插件为个人实例创建受管的 `~/.config/pi/server/default/models.json` 链接。若已有独立配置则保留它并拒绝接管。原生界面添加的其他提供商仍由 Pi 管理。切勿将个人授权文件加入项目或发给他人。

## 开发环境和联网

在 `~/work` 为每个项目建独立目录。使用普通用户和项目级依赖，例如 `python3 -m venv .venv`。GitHub CLI 已安装，登录需另行授权。在 Global → Development environment 检测或导出工具信息。终端支持 `tools list`、`tools check`、`tools verify`、`tools export`、`tools outdated <新版同架构清单路径>`。最后一项比较两份版本记录，不联网上报或自动升级。

VOS 应用配置中 `VI_ROAM_NETWORK_LIMIT` 设置权限上限。用户在 V-Scheduler 设置页查看状态后选择 internet、internal 或 isolated。internet 默认通过 HTTP 代理访问公网 IPv4 的 80/443 端口，internal 仅允许管理员在 `VI_ROAM_INTERNAL_TARGETS` 中配置的私有 IPv4:端口，两者都可使用本机推理。isolated 仅保留本机推理和必要的平台接入。切换到更严格的模式会断开不再允许的连接。内网列表不接受宿主地址和 172.16.0.0/12。仅配置可信服务。忽略代理的工具没有直接外网连接，SSH 直连和外部预览未开放。

这是指定设备的内部候选版本。普通浏览器能找到设备，但默认不信任两张测试证书。请勿忽略安全告警。主应用升级后需等待子项目恢复健康再进入。构建和验证步骤见[联调记录](docs/p0-d-validation.md)。
