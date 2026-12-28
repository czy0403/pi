# Vi Roam

[本机 Docker](docs/development.md) · [设计规范](DESIGN.md) · [P0-B 实测](docs/p0-b-validation.md) · [阶段目标](docs/delivery.md)

## 打开 tc35 测试工作台

在 Mac 的 VAI 根目录运行以下命令。需要已有的 tc35 SSH 身份、局域网访问和 Chrome。

```sh
apps/pi/ictrek.app/scripts/open-pilot.sh
```

脚本通过已信任的 SSH 连接读取设备证书的公钥指纹，启动临时 Chrome 配置。仅该浏览器把 roam-p0.test 映射到设备，系统 DNS 和钥匙串保持原样。测试浏览器只用于本次联调，退出整个临时浏览器后删除临时配置。设备或 Gateway 重启后重新运行脚本。

使用本次绑定的 VOS 管理员账号登录，选择「工作台 → 使用 VOS 继续」。也可以先点「在新窗口打开」再授权。用「退出工作台」释放当前授权，15 分钟后需重新授权。不要在此实例存放真实凭据或生产数据。实例只启用回环网络，暂不能调用模型服务。

这是指定设备的内部候选版本。普通浏览器无测试域名和证书配置时不能直接打开工作台。主应用升级后需等待子项目恢复健康再进入。构建和验证步骤见[联调记录](docs/p0-b-validation.md)。
