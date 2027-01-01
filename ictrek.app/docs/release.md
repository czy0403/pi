# Vi Roam 发布与升级

当前未正式上架。已有发布脚本与工作流（`ictrek.app/scripts/build_images.sh`、`ictrek.app/scripts/feishu_release.py`、`ictrek.app/scripts/update_version.sh`、`.github/workflows/vos-release.yml` 及单测 `ictrek.app/scripts/test_release_pipeline.py`）。实际发布仍以 VAI 的 [应用发布规则](../../../README.md) 与当前授权范围为准。

## 首发前置条件

- [VR-018](tasks/README.md) 完成同一候选的[验收](testing.md)，列明局域网、平台信任、离线和模型服务前提。核对双语商店资料、使用指南、对应语言的完整 VOS 外壳截图、支持范围与[合规证据](compliance.md)。
- [当前工作流](../../.github/workflows/vos-release.yml) 引用 `ictrektech/V-Scheduler/.github/actions/request-vos`。VAI 的 `apps/templates/vos-release.yml` 已使用 `ictrektech/vos-actions/.github/actions/request-vos`、`vos-appstore` 环境与 `VOS_DISPATCH_TOKEN`。VR-017 需核对目标仓库、固定版本、输入、权限及集中发布端契约，验证前不能认定流程可用。
- 正式版使用已提交源码。保留应用版本、上游版本、双方提交、各架构两类镜像的不可变引用与摘要、包校验值和关联验收记录。候选完成、创建 Release、请求集中发布和商店可安装分别记录。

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

## 统一镜像构建、推送与飞书登记

在对应架构的 Linux 构建机上（同步本地已提交源码后），可使用统一脚本封装构建、校验、推送与飞书登记：

```sh
# 仅本地构建并校验（默认不推送、不写飞书）
bash ictrek.app/scripts/build_images.sh --target amd --version 0.1.0
bash ictrek.app/scripts/build_images.sh --target arm --version 0.1.0

# 仅重建单个受影响组件
bash ictrek.app/scripts/build_images.sh --target arm --gateway-only --version 0.1.0

# 正式推送并在远端 manifest 校验通过后登记到飞书发布表（须具备写权限 ~/.feishu.json）
bash ictrek.app/scripts/build_images.sh --target amd --version 0.1.0 --push --feishu
bash ictrek.app/scripts/build_images.sh --target arm --version 0.1.0 --push --feishu
```

- 默认飞书页签映射与 `ictrek.app/scripts/package.sh` 一致：`amd` → `AMD_with_cuda`，`arm` → `ARM_with_cuda`（可用 `--sheet` 覆盖或重复指定）；组件列为 `vi-roam-gateway` 与 `vi-roam`，表格固定 ID 为 `Htotsn3oahO1zxt73YMcaB1zn8e`。
- `feishu_release.py` 仅允许使用写权限 `~/.feishu.json`，显式拒绝只读打包凭据 `.feishu.components.json`；新组件列只追加在从 B 列开始的连续组件块之后，日期行统一规范为 `YYYYMMDD`。
- `build_images.sh` 不修改 `ictrek.app/VERSION`；推送与写飞书均为显式开关，且 `--feishu` 必须与 `--push` 或 `--feishu-only` 联用，确保先通过 `docker manifest inspect` 验证远端可拉取。

## 正式交付

以下描述当前脚本和待核对步骤。发布动作需单独授权，先完成上述前置条件。

1. 确认正式组织仓库、应用 ID、VAI 清单收录、版本与标签可用性。按目标工作流配置只读发布表凭据及集中发布所需的受限权限。
2. 核对已提交源码、双架构镜像可拉取、发布表记录和最终包引用一致。确认候选到正式版可顺序升级。
3. 版本源为 [VERSION](../VERSION)，计划首发 `0.1.0`。现有 [update_version.sh](../scripts/update_version.sh) 支持 `current`、`patch`、`minor`、`major` 或指定版本。脚本检查本地和远端的触发标签与公开标签，仅创建并推送 `vos-vi-roam-v<version>` 触发标签。
4. 当前工作流监听上述标签，执行自测和打包，生成 `vi-roam_<version>_pull.tar` 与发布说明，创建公开标签及 GitHub Release。集中发布步骤存在上述差异。正式执行后分别核对资产摘要、集中发布器读取结果和商店 stable 渠道实际安装版本。

## 已有实例

[主应用与个人实例升级](adr/0020-upgrade-safety.md)分开验收。先证明主应用升级不会中断任务或能可靠拦截，再验证上一版协议兼容、空闲自动升级、忙碌延迟及长期滞留提示。失败保留原有数据和诊断信息，避免重复初始化。数据库或依赖不兼容时先验证备份、恢复和回退步骤。

不为未正式投入使用的候选域名、具名卷或数据库开发历史迁移。已有数据不得因此删除、覆盖或转让。正式基线前用两个连续版本验证完整升级与恢复。

## 标签兼容性

`vos-vi-roam-v0.1.0` 只触发流水线，公开标签计划为 `v0.1.0`。核对目标组织仓库中上游标签、公开 Release 与 `build-binaries.yml`、`ci.yml` 的触发范围。禁止移动或覆盖历史标签。

若计划的公开标签已被其他发布占用，选择未占用且符合 VOS 升级顺序的独立产品版本，同步更新包版本、触发标签和公开标签。保留所有历史标签及产物。
