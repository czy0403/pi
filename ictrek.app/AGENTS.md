# Vi Roam 维护约定

本目录为 Pi fork 的 VOS 适配范围。先阅读上级仓库约定、[产品范围](docs/product.md)和[架构设计](docs/architecture.md)。从[工作索引](docs/tasks/README.md)定位任务，对照[能力清单](docs/capabilities.md)与当前源码。历史候选记录仅说明对应版本，不能把设计目标或局部实测当作正式支持。

- 按需查阅[领域术语](docs/GLOSSARY.md)、[设计决策](docs/adr/)、[平台需求](docs/platform-requirements.md)与[设备兼容性](docs/hardware-compatibility.md)。
- 优先在本目录实现接入服务、插件、构建与文档。独立发布工作流放在仓库 .github/workflows/。遵循[上游同步手册](docs/upstream-sync.md)，避免改动上游及依赖锁文件。
- 按[开发约定](docs/development.md)选择环境。仅 Vi Roam 非 VOS 功能可在 Mac Docker 调试。真实平台联调通过安装或升级候选包完成。
- 依据当前挂载的 VOS 规范及目标版本实现核对平台行为，按[验收用例](docs/testing.md)和[阶段计划](docs/delivery.md)记录结果。保护个人数据和凭据。
- 发布前查阅[发布手册](docs/release.md)和[合规清单](docs/compliance.md)。文档中的版本号、设备、标签和流程仅描述方案，执行范围以当前任务授权为准。
