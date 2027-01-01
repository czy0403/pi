# Vi Roam Gateway 管理个人实例的访问与预览

首版面向单台 VOS 设备，采用 Go 实现 Vi Roam Gateway，用 SQLite 持久化用户与实例的绑定、版本、资源限制和授权状态，实例实际运行状态以 VOS 为准。个人模型 Key 只由个人实例持久化。

P0 曾考虑每实例独立 HTTPS 端口。首版按 [ADR-0018](0018-trusted-lan.md) 使用平台可信独立源。内嵌和独立窗口均需通过 VOS 认证。每次连接都校验访问权限，禁止绕过 Gateway 直连实例。开发服务预览也需要鉴权，预览内容与平台和工作台分源。

默认阻止实例访问其他实例、Gateway 管理接口、Docker Socket 和 VOS 内部管理服务。出站权限遵循[实例网络模式](0017-instance-network-modes.md)，SSH 按条件开放。
