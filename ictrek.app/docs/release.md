# Vi Roam 发布与升级

这是发布设计，尚未配置发布工作流。以 VAI 的 [应用发布规则](../../../README.md) 与当前挂载的 VOS 规范为准。

## 候选验收

内部候选包允许使用工作树改动。记录上游与 fork 提交、dirty 状态、包版本、架构、Profile 和完整镜像引用。先用真实 VOS 验证候选版本可顺序升级到正式版，禁止强制降级。候选包只用于内部正常安装或升级，不进入 GitHub Release 或商店。

## Gateway 镜像

Gateway 镜像使用 `FROM scratch`，同时承载 `/gateway`、`/mdns`、`/egress` 与 `/provisioner` 四个服务程序，必须为目标 Linux 架构的 `CGO_ENABLED=0` 静态二进制。不要手工分步执行 `go build` 后直接 `docker build`。

在对应架构的 Linux 构建机上（或通过 `--arch` 指定 `arm64`/`amd64`），从 `ictrek.app` 目录运行统一构建脚本：

```sh
bash p0/gateway/build-gateway.sh --arch arm64 "vi-roam-gateway:$IMAGE_VERSION"
```

脚本会在临时目录中隔离源码并显式使用 `GOOS=linux GOARCH=<arch> CGO_ENABLED=0 go build -trimpath` 编译四个程序，避免在源码树留下二进制或改写 `go.mod`/`go.sum`；构建前后都会运行 `p0/gateway/verify-gateway.py` 校验 ELF 架构、无 `PT_INTERP` 与 `DT_NEEDED` 动态依赖、常规文件及可执行权限、Compose `entrypoint` 一致性，并在同架构宿主上执行 `FROM scratch` 最小启动检查。`scripts/package.sh` 在打包候选包前也会自动调用同一校验，拦截动态链接或架构不匹配的 Gateway 镜像（仅在跨架构无仿真环境时可显式设 `GATEWAY_VERIFY_SKIP_EXEC=1`）。

校验器自身的正/反向单元测试可随时执行：`python3 p0/gateway/test_verify_gateway.py`。

## 个人实例镜像

在对应架构的 Linux 构建机上，从 Pi 仓库根目录执行。使用本机 Docker 引擎的 BuildKit，确保同一构建器能访问本地工具镜像。将 `IMAGE_VERSION` 设为本次实例版本。工具镜像只含 Node 和用户终端工具，可以按架构复用。更新基础镜像、工具或版本策略时重新构建并核实工具清单。

```sh
set -eu
: "${IMAGE_VERSION:?set the instance version}"
instance=ictrek.app/p0/instance
tools_image=vi-roam-tools:bookworm-slim
image=vi-roam:$IMAGE_VERSION
docker build -t "$tools_image" - < "$instance/Toolchain.Dockerfile"
docker build -f "$instance/Dockerfile" --build-arg BASE="$tools_image" \
  --build-arg IMAGE_VERSION="$IMAGE_VERSION" -t "$image" .
docker image inspect --format '{{.Architecture}} {{.Id}} {{.Size}}' "$image"
docker run --rm -i --pull=never --init --network none --cap-drop ALL \
  --security-opt no-new-privileges:true --tmpfs /bridge:uid=1000,gid=1000,mode=700 \
  --entrypoint sh "$image" -s < "$instance/verify-runtime.sh"
```

构建阶段使用本仓库的 Roam 发布脚本编译程序，按锁文件安装运行依赖，只带目标架构的 Linux `pi-env`。最终镜像保留插件编译需要的 esbuild、内置插件、文档和用户工具，不含完整仓库、开发依赖、调试映射和构建缓存。服务启动和登录共用打包后的入口。开发镜像仍按源码启动。

验证命令用全新容器检查预装工具、本机守护进程、离线启动、三个托管插件和登录链接生成。不要挂载真实 Home 或业务目录。输出的 `/opt/pi` 字节数只衡量应用目录，整镜像体积以同架构的 `docker image inspect` 为准。继续用 `ictrek.app/scripts/inventory.sh` 核实清单和 SBOM，并按候选流程在 VOS 验证持久化、终端和会话恢复。

## 正式交付

1. 核对应用 ID、已发布版本和历史标签。版本源为 ictrek.app/VERSION，首发计划 0.1.0，工作流触发标签示例 app-vi-roam-v0.1.0。关于页面及发布说明同时展示产品版本、上游版本和提交标识。
2. 首发前核对中央发布器白名单、受保护环境、发布凭据、应用清单和 VAI 引用。父仓操作及对外写入遵循当次授权范围。
3. 使用已提交源码，在对应远程主机构建受影响的 vi-roam 与 vi-roam-gateway 镜像。按 Profile 分别验证和记录飞书镜像列，未变组件仅复用已验证的引用。检查子项目模板使用的镜像。
4. 经应用版本脚本和 VAI 工作流模板触发 GitHub Actions，生成标准 pull 包。核查最终内部归档、离线启动检查及各架构安装结果。首版不提供含镜像的离线安装包。
5. 验证正式 GitHub Release、可下载资产、中央发布结果、商店 stable 渠道及安装版本。更新中英文使用文档，记录实际交付结果。

## 已有实例

升级主应用后检查每个子实例。新实例使用新版，空闲实例自动升级，忙碌实例待任务完成再升级。管理员可查看待升级实例和长期滞留提示。迁移不兼容时先确认可恢复备份及回退步骤。失败时保留原有数据和诊断信息，避免重复初始化。

## 标签兼容性

[工作流模板](../../../templates/vos-release.yml)用 v 加应用版本创建公开 Release，[共享请求动作](../../../V-Scheduler/.github/actions/request-vos/action.yml)按同一格式验证。因此 app-vi-roam-v0.1.0 只触发流水线，当前公开标签仍为 v0.1.0。正式发布前核实目标仓库标签归属、上游同步冲突和工作流触发范围。若历史标签指向不同提交，禁止移动或覆盖。首发标签可用性尚未验证。

若计划的公开标签已被其他发布占用，选择未占用且符合 VOS 升级顺序的独立产品版本，同步更新包版本、触发标签和公开标签。保留所有历史标签及产物。
