# Vi Roam 发布与升级

已落地通用发布流水线脚本与工作流（`ictrek.app/scripts/build_images.sh`、`ictrek.app/scripts/feishu_release.py`、`ictrek.app/scripts/update_version.sh`、`.github/workflows/vos-release.yml` 及单测 `ictrek.app/scripts/test_release_pipeline.py`）。实际发布仍以 VAI 的 [应用发布规则](../../../README.md) 与当前授权范围为准。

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

1. **版本与触发脚本**：版本源为 `ictrek.app/VERSION`（当前 `0.1.0`），触发标签前缀统一为 `vos-vi-roam-v`（与 VAI 发布模板对齐）。正式发版在本地干净分支执行 `bash ictrek.app/scripts/update_version.sh current`（首发 `0.1.0`）或 `patch|minor|major|<X.Y.Z>`；脚本检查本地与远端均不存在 `vos-vi-roam-v<version>` 和 `v<version>` 后，仅创建并推送 `vos-vi-roam-v<version>`。
2. **GitHub Actions 流水线**：`.github/workflows/vos-release.yml` 监听 `vos-vi-roam-v*`，依次执行自测、写入只读 `$HOME/.feishu.components.json`、运行 `REQUIRE_DOCKER_CONFIG=1 bash ictrek.app/scripts/package.sh` 生成 `vi-roam_<version>_pull.tar`、生成含产品版本/上游 Pi Roam 版本/源码提交的 Release Notes 并通过 `gh api` 创建公开 `v<version>` 标签与 GitHub Release，最后调用固定提交的 `ictrektech/V-Scheduler/.github/actions/request-vos` 附加集中发布请求。
3. **首次正式发布前待完成项（需外部权限或授权）**：
   - 确认目标发布仓库（当前 `origin` 为个人仓库 `czy0403/pi.git`；正式发布需迁入 `ictrektech` 组织仓库并纳入 VAI `main` 的 `.gitmodules`）。
   - 在目标发布仓库配置只读飞书 Secret：`FEISHU_APP_ID` 与 `FEISHU_APP_SECRET`（无需任何商店凭据或 PAT）。
   - 在 `x86_64` 与 `arm64` 构建机上使用已提交源码执行 `build_images.sh --push --feishu`，确认双架构镜像可拉取且飞书两页签均已登记最新不可变标签。
   - 核对 `v0.1.0` 在目标仓库未被占用后触发 `vos-vi-roam-v0.1.0`，确认 GitHub Release 资产、集中发布器回下载与商店 `stable` 渠道版本。
   - 正式版安装验证后，补齐中英文飞书用户使用指南及对应语言完整 VOS 外壳截图。

## 已有实例

升级主应用后检查每个子实例。新实例使用新版，空闲实例自动升级，忙碌实例待任务完成再升级。管理员可查看待升级实例和长期滞留提示。迁移不兼容时先确认可恢复备份及回退步骤。失败时保留原有数据和诊断信息，避免重复初始化。

## 标签兼容性

[工作流模板](../../../templates/vos-release.yml)用 v 加应用版本创建公开 Release，[共享请求动作](../../../V-Scheduler/.github/actions/request-vos/action.yml)按同一格式验证。因此 `vos-vi-roam-v0.1.0` 只触发流水线，公开标签仍为 `v0.1.0`；流水线通过 `gh api` 创建公开标签，避免本地重复打标。上游仓库已存在 `v0.10.0`～`v0.19.2` 等标签，但 `v0.1.0` 尚未使用；正式发布前需在目标组织仓库再次核实标签归属与 `build-binaries.yml`/`ci.yml` 的触发范围。若历史标签指向不同提交，禁止移动或覆盖。

若计划的公开标签已被其他发布占用，选择未占用且符合 VOS 升级顺序的独立产品版本，同步更新包版本、触发标签和公开标签。保留所有历史标签及产物。
