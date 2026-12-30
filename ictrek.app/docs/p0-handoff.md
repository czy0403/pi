# Vi Roam P0 开发交接

当前已完成 [p0.16 默认远程入口验收](p0-16-validation.md)、[p0.17 tc207 精简镜像与静态 Gateway 验收](p0-17-validation.md)、[P4.1/P4.2 通用多架构包与 tc201（AMD64）实机验收](p4-2-validation.md)、[P4.1/P4.2 tc207（ARM64）实机升级验收](p4-2-arm-validation.md) 以及 **P4.3 正式发布流水线代码与单测**（`build_images.sh`、`feishu_release.py`、`update_version.sh`、`.github/workflows/vos-release.yml` 与 `test_release_pipeline.py`，触发前缀统一为 `vos-vi-roam-v`；尚未执行真实发版）。同时记录了 `tc201` `20261224.3` 与 `tc207` `20261226.2` 均复现的 `vos-platform-backend` 主应用 `compose_down` 残留清理误删 `app-project` 子实例平台侧待修缺陷。下一阶段按 [发布手册](release.md#正式交付) 完成外部前置准备（迁入 `ictrektech` 组织仓与 VAI `.gitmodules`、配置仓库飞书只读 Secret、授权执行双架构镜像推送与飞书登记、触发 `vos-vi-roam-v0.1.0`、补齐中英文用户指南与截图），并在 `vos-console` 上线子源解析后补跑公网冒烟复验。先读最新记录，保留现有实例和本地未提交改动。

P0-A 已完成。P0-B、P0-C、P0-D、p0.13、p0.14、p0.15 与 p0.16 均已在 tc35 留下实机记录，详见 [p0.13](p0-13-validation.md)、[p0.14](p0-14-validation.md)、[p0.15](p0-15-validation.md) 与 [p0.16](p0-16-validation.md)。继续验收前先核对现有实例和授权范围。下列 P0-A 范围限制保留为首次交付记录。

## 换机续接

在已有的 Pi fork 工作区核对 origin 和本地改动。若当前为干净的 main，运行 `git pull --ff-only origin main`。VAI 父仓记录的版本可能较旧，切换工作区后核对 Pi 提交。开发无需重新安装应用。

[P0-D 单端口候选](p0-d-validation.md)已升级到 tc35。实机验证需能访问 tc35 的 SSH 和 HTTPS 1180。使用本机配置的 SSH 身份，先核对 `ssh -G tc35` 的主机、用户及可信主机密钥。Windows 或 Mac 按[启动说明](../README.md)进入工作台。若仅能访问默认远程入口，保留现有实例并先做代码工作。

1. **普通浏览器证书信任（低优先级，暂缓实施）**：当前局域网自签证书在未配置指纹的普通浏览器中会触发证书告警，跨站 iframe 仍受证书与分区限制（见 [401 与 1180 补查](p0-b-validation.md#401-与-1180-补查)）。**明确不采用**“每台设备生成单机根 CA 供用户下载后手工导入系统/浏览器信任库”的做法（下载本身不自动信任、各端操作割裂且有安全卫生风险）。建议正式方案：① 主方案采用**受控公共域名 + ACME DNS-01 自动签发公信通配叶证书**（平台分配设备子域并代理受限 DNS-01 验证，设备本地生私钥，经 `ROAM_TLS_DIR` 或平台证书通道自动轮换，局域网配合本地解析指向内网 IP，外网与 `p0.16` 远程入口统一域名体系）；② 封闭受管内网可由企业 IT 通过 MDM/域控统一预置内网 CA。现阶段保留 `ROAM_TLS_DIR` 接入点，内部自签证书仅作开发/内测回退，配合 `open-pilot` 使用。
2. VOS 新默认远程入口（`vos-console` relay + `com.ictrek.vos-http`，`https://<device-id>.d.ictrek.com`）已支持根路径、WebSocket 转发及 `*.d.ictrek.com` 单层通配 DNS/证书/Traefik/Cookie；Vi Roam 侧已在 `p0.16` 落地双入口物理隔离（`:8080` 仅 `web` 局域网 / `:8082`+`:8081` 仅 `web-internal`）、`<device-id>--r/p-<sub8>.d.<domain>` 单标签同站分源与远程 CSP 源改写，并在 tc35 通过真实 Chrome 159 双浏览器 + V-Scheduler 本地模型跨设备恢复续聊实测（见 [p0-16-validation.md](p0-16-validation.md)）。待 `vos-console` `DeviceGateway::parse_host_value` 放开 `--<slot>` 子源解析（见 [ictrektech/ictrek-monorepo#12](https://github.com/ictrektech/ictrek-monorepo/issues/12)）后，即可免改 Vi Roam 完成公网冒烟复验。
3. 多用户按需部署、并发去重、跨用户隔离、禁用停机恢复与同名重建隔离已在 `p0.14` 实机通过；Gateway 管理页与 RBAC、外部 VOS 目录授权与撤权收敛、独立预览与实时断连、工作区协作与 SSH 限制已在 `p0.15` 实机通过（同时记录了 VOS 平台侧 `exposed_path` 周期收敛覆盖 `2770→0755` 的待修缺陷，见 [p0-15-validation.md](p0-15-validation.md)）。

## 先读

在同一个 VAI 工作区阅读[维护约定](../AGENTS.md)、[架构](architecture.md)、[开发环境](development.md)、[阶段计划](delivery.md)与[验收用例](testing.md)。设计时查阅的 VOS 应用规范版本为 3.23.0，实施时以当前挂载的规范和目标设备版本为准。

## P0-A · Mac 本地 Docker

1. 记录本地 fork 提交、工作树状态、Pi Roam 版本、Docker 上下文及架构。当前环境为 Apple Silicon、Colima、Linux ARM64 容器。允许在 Mac Docker 中开发和验证非 VOS 功能。
2. 在 ictrek.app 内提供可复用的 Dockerfile、Compose 和开发命令。使用 fork 源码构建 Pi Roam 与所需的 pi-env，保持上游源码和依赖锁文件不变。开发配置兼顾独立 Linux 开发机。
3. 单实例仅绑定本机回环地址。使用原生登录和隔离的开发数据，验证页面交互、插件加载与热更新、终端、文件编辑及保留卷重建后的会话与文件持久化。
4. 仅在有可用且已授权的真实模型时验证模型调用，否则标记未验证。不模拟 VOS 或模型服务，不连接远程 VOS 设备，不启动 P0-B。

交付可运行环境、启动与停止、日志和更新命令、开发文档及 P0-A 验证记录。说明本机访问地址和安全登录方式，不在文档中写入令牌。验证结束后保留运行环境供用户体验，记录尚待 P0-B 验证的事项。

## P0-B · 真实 VOS

1. 恢复设备访问后，基于 P0-A 成果制作并安装最小候选包。核实子项目接口路径与所需权限，验证个人实例创建和复用。规范与后端曾出现 project 和 projects 路径差异。
2. 用两个真实账号验证 Fastpath、独立窗口 OIDC、拒绝授权后重试、账号切换、WebSocket 重连和跨实例隔离。检查原生 /chord、/sw.js、浏览器存储与预览页面隔离。
3. 分别记录局域网独立 HTTPS 端口和默认远程入口结果。默认远程隧道只转发 1180，需实际打开原生工作台并保持交互。

交付最小接入原型与真实 VOS 可行性报告。若单入口与分源隔离冲突，记录备选方案、维护代价和安全影响，单独评审。完成后再确定 P1 实现。

## 共同边界

每阶段逐项列出通过、失败、未验证及证据，说明是否保持上游零修改。若必须修改上游，先单独评审。本交接不授权发布、远程 Git 操作或 VAI 父仓变更。
