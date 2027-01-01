# Vi Roam 能力与证据清单

VR-001 按 Pi 提交 `862e75d670` 核对。下表记录源码和历史证据，本批未重新部署或执行测试。历史候选来自不同提交、设备与浏览器，不能合并认定一个正式版本已通过。[任务索引](tasks/README.md)给出应用工作，[平台需求](platform-requirements.md)列出外部依赖。

**证据口径**。“有实现”表示找到代码路径。“局部实测”只覆盖所引记录中的组合。“失败”指已有反例。“待证”表示没有足够证据。“必需”未通过阻断首发，“条件”未通过关闭该能力，“延期”不计入首发通过率。

| 能力与范围 | 当前实现和证据 | 差距与验收重点 | 任务与平台依赖 |
|---|---|---|---|
| 安装与配置 · 必需 | [Manifest](../src/manifest.yml) 与[双架构 Compose](../src/docker-compose.yml) 有实现，[AMD64](p4-2-validation.md) 和 [ARM64](p4-2-arm-validation.md) 有候选升级记录 | 商店新装、最小配置、无调度器和断网首建待证 | VR-011 · VOS-06 |
| 可信局域网 · 必需 | [Discovery](../p0/discovery/main.go)、[TLS](../p0/gateway/tls.go) 和 [Orin 浏览器试验](p0-17-validation.md) 依赖试点信任配置 | 正常浏览器、地址变化、无缓存离线解析待证 | VR-004 · VOS-04、VOS-05 |
| 独立工作台 · 必需 | [会话协议](workspace-session.md) 依赖原入口续期，[入口](../p0/gateway/index.html) 仍有证书确认流程 | 原页关闭后独立续期、真实退出和换号撤权待证 | VR-010 · VOS-07 |
| 个人预览 · 必需 | [预览代理](../p0/gateway/preview.go) 在 [p0.15](p0-15-validation.md) 局部实测 HTTP、WebSocket、撤销 | 由真实新窗口获得授权待证，核对平台桥接可用性，关闭分享 | VR-010 · VOS-05、VOS-07 |
| 使用与管理权限 · 必需 | [绑定](../p0/gateway/store.go)、[管理](../p0/gateway/admin.go) 和 [p0.14](p0-14-validation.md) 有多用户证据。Manifest 只定义管理权限 | 补使用授权和无在线页面时的撤权停机，验证同名账号、越权及最小平台权限 | VR-006 |
| 个人 Home · 必需 | [AMD64](../src/projects/vi-roam-instance-amd/docker-compose.yml) 和 [ARM64](../src/projects/vi-roam-instance-arm/docker-compose.yml) 模板均挂载具名卷，升级后文件有保留记录 | 受管持久存储、通信路径分离、存储不可用时拒绝写入待证 | VR-005 · VOS-08 |
| 开发与后台任务 · 必需 | [p0.13](p0-13-validation.md) 有 Python 修复、Node 任务记录，[p0.16](p0-16-validation.md) 有跨浏览器恢复记录 | 同一候选复测工具调用、关闭页面、重启后结果核对和防重放 | VR-009、VR-015 |
| 实例资源 · 必需 | [实例桥接](../p0/instance/bridge.mjs) 和 [p0.15](p0-15-validation.md) 局部实测 cgroup 限制与审计 | 设备并发、峰值、容量告警和资源不足时的行为待证 | VR-007 · VOS-10 |
| 实例联网 · 必需 | [Egress](../p0/egress/main.go) 和 [网络设置](../plugins/scheduler/web.tsx) 已有三种模式，设置与模型插件耦合 | 独立控制，核对每类进程、已有连接及模型转发的数据边界 | VR-008 |
| 模型服务 · 必需流程，服务可选 | [授权](../p0/gateway/scheduler.go) 和[目录](../p0/instance/models.mjs) 有实现。[p0.13](p0-13-validation.md) 同步 10 个、默认可见 4 个，[p0.17](p0-17-validation.md) 的对话未证明工具调用 | 跳过引导、目录与实际执行位置、授权过期和无自动云回退待证 | VR-008、VR-009 |
| 升级 · 必需 | [Provisioner](../p0/provisioner/main.go) 可恢复部分实例。主应用升级在 [AMD64](p4-2-validation.md) 与 [ARM64](p4-2-arm-validation.md) 均误删忙碌子容器，**失败** | 不能用文件保留或实例接口返回 409 证明任务连续。核对平台流程与新旧实例协议 | VR-012 · VOS-01、VOS-03、VOS-09 |
| 备份、卸载与恢复 · 必需 | 历史记录仅证明部分重建后文件仍在 | 导出、整机重启、保留重装、确认删除及至少一次真实恢复待证 | VR-013 · VOS-08、VOS-11 |
| 品牌与语言 · 必需 | [入口](../p0/gateway/index.html) 与[管理页](../p0/gateway/admin.html) 有主题及语言适配，[p0.15](p0-15-validation.md) 局部实测 | 独立图标、关于页、自建文案、商店与指南待验 | VR-014 |
| 诊断 · 必需 | [系统日志](../p0/gateway/syslog.go) 与 [p0.15](p0-15-validation.md) 有审计记录 | 本地预览、脱敏导出、故障恢复路径待证 | VR-015 |
| 供应链和交付 · 必需 | [工具清单](tools.md)、[盘点脚本](../scripts/inventory.sh) 和[工作流](../../.github/workflows/vos-release.yml) 已有。[p0.13](p0-13-validation.md) 有早期 ARM64 实例 SBOM，P4 未完成 Syft | 双架构两类镜像 SBOM、许可审查、集中发布接口和同版验收待证 | VR-016、VR-017、VR-018 |
| 外部目录 · 条件 | [挂载逻辑](../p0/gateway/mounts.go) 局部实测，平台覆写权限在 [p0.15](p0-15-validation.md) **失败** | 关闭受影响挂载，核对周期收敛、撤权和真实目录不变 | VR-005、VR-006 · VOS-02 |
| SSH、用户插件、休眠 · 条件 | [SSH 代理](../p0/instance/ssh-proxy.mjs) 有握手记录，独立 Docker 可加载插件 | 管理开关、进程隔离、撤销和可靠空闲判断分别待证 | VR-007、VR-008、VR-010 |
| 公网、协作与分享 · 延期 | [远程](../p0/gateway/remote.go) 仅有[模拟路径](p0-16-validation.md)。[协作](../p0/gateway/collab.go) 有试验，[桥接](../p0/instance/bridge.mjs)停止任务作用于实例，未证明可逐请求撤销 | 关闭入口、接口及实际授权路径。将来另验真实隧道、队列取消、共享凭据和执行边界 | VR-010 · VOS-12、VOS-13 |

更新时保留原记录，补入新候选标识、实测组合、结果与剩余限制。只有[首版验收](testing.md)达到对应门槛后才更新支持范围。
