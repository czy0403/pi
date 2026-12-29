# Vi Roam 架构设计

本文描述设计目标。参见[术语表](GLOSSARY.md)、[阶段计划](delivery.md)和[验收用例](testing.md)。

## P0 的两种运行环境

- **P0-A 独立 Docker**。浏览器通过本机回环地址访问单个 Pi Roam 容器，使用上游原生登录、独立数据卷和开发工作目录。无需 Gateway、VOS 或 V-Scheduler。先在 Mac 的 Colima 上验证，保留独立 Linux 开发机复用同一 Compose 配置的能力。
- **P0-B 真实 VOS**。恢复设备访问后，安装最小候选包，接入 Gateway、平台认证和个人子项目。验证下文的访问与隔离设计。独立容器通过验收仅说明 P0-A 可行。

两阶段的交付条件见 [P0 交接](p0-handoff.md)。

## 从打开工作台到完成编程任务

1. 用户从 VOS 同域入口完成 Fastpath 授权。独立窗口使用标准 OIDC 授权码流程和 PKCE。Gateway 验证身份，以稳定用户标识查找实例，首次访问按需创建 VOS 子项目。
2. Go Gateway 在 SQLite 中记录绑定、版本和资源限制，向 VOS 查询实际状态。Pi Roam 登录插件建立个人会话。工作台与平台分源，平台凭据不得交给工作台或用户插件。
3. 用户选择个人工作目录，在原生界面发起任务。V-Scheduler 插件按个人权限同步对话模型，用户确认模型选择。实例直接调用模型，Gateway 不持久化模型 Key。也支持上游自带的独立提供商。
4. 用户退出后断开页面连接，后台继续执行。再次登录可回到原实例。账号禁用时停止实例并保留数据。

## 访问与存储边界

- [浏览器隔离](adr/0006-isolate-roam-web.md)与[远程访问](adr/0012-remote-access.md)必须同时成立。局域网试验独立 HTTPS 端口。默认远程入口仅转发 1180，需验证单入口下的隔离机制。路径前缀本身无法隔离同源存储，开发预览也不得与工作台共享可信来源。
- [个人实例](adr/0003-personal-projects.md)只持久化自己的配置、凭据、会话、插件与文件。外部目录按[授权边界](adr/0005-personal-extensions-and-storage.md)开放。用户进程不得读取平台管理凭据。
- [共享会话](adr/0014-shared-session-authority.md)按智能体实际能力控制授权。预览分享与协作邀请分别授权。管理员通过单独入口管理资源，遵守[访问规则](adr/0013-access-and-collaboration.md)。

## 维护入口

接入层界面、Gateway 入口与 Pi Roam 视觉桥接见[设计规范](../DESIGN.md)。

个人兼容端点的自动发现与密钥复用边界见[模型同步插件设计](compatible-model-sync.md)。P0-A 已实现[本机 Magpie 目录同步](development.md#magpie-模型同步)，V-Scheduler 的个人授权仍按 [ADR-0008](adr/0008-direct-personal-inference.md) 单独处理。

[开发联调](development.md) · [上游同步](upstream-sync.md) · [发布与升级](release.md) · [架构决策](adr/)

## 个人开发环境

预装工具的来源、版本策略、逐架构清单、维护命令、只读设置页和 SBOM 见 [p0.13 预装工具管理验收](delivery.md#预装工具管理)。

p0.13 的个人实例镜像计划预装 Bash、常用 Linux 工具、curl、wget、jq、Git、Git LFS、GitHub CLI（`gh`）、OpenSSH 客户端、ripgrep、fd、find、Node.js、npm、pnpm、Python、pip、uv、GCC、G++、Make、zip、unzip 和 tar。Go、Rust、Java 等由用户按需扩展。

默认工作目录为 `~/work`，新项目各用一个子目录。用户可通过 Pi Roam 原生目录选择器切换项目。智能体以普通用户身份按原生执行授权和实例网络策略安装项目依赖、用户级工具以及克隆和更新 Git 仓库。实例不提供 sudo、宿主机 Docker Socket 或特权容器。个人 Home 和工作目录的升级策略见 [ADR-0016](adr/0016-instance-development-environment.md)。
