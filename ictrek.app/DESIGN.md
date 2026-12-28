# Vi Roam VOS 适配层设计规范

本文约束 `ictrek.app` 自己拥有的界面，重点是 VOS 授权入口和进入 Pi Roam 前的工作台框架。Pi Roam 原生界面仍是视觉上游；本目录只维护接入所需的视觉桥接，不修改上游源码或依赖锁文件。

## 适用范围

适用：

- VOS 授权入口、错误与加载状态：[p0/gateway/index.html](p0/gateway/index.html)。
- Gateway 入口的本地令牌与组件样式：[p0/gateway/gateway.css](p0/gateway/gateway.css)。
- 进入 Pi Roam 后由 Gateway 提供的外层会话条和退出入口。
- `ictrek.app` 未来新增的、在 Pi Roam 原生页面之外绘制的接入界面。

不适用：

- Pi Roam iframe 内的页面、组件、插件和主题；它们继续使用上游 Elanor。
- VOS 自身的应用抽屉、导航和平台页面。
- 终端 Pi 的 TUI 主题。终端端遵循 Pi 自己的终端主题规范，不套用本文件。
- 原生 Pi Roam 插件。插件直接使用 Elanor 组件和语义令牌，不需要本文件的静态桥接实现。

视觉基线是 Pi Roam 1.12.0 使用的：

- `@earendil-works/design-tokens@0.2.3` 的 Pi 品牌令牌；
- `@earendil-works/elanor-react@0.3.3` 的控件与 EmptyState 语义；
- `@earendil-works/elanor-fonts@0.3.0` 的 Niphra Sans；
- Pi Roam 对 UI 字体的项目覆盖：界面使用 Niphra Sans，正文仍可使用品牌 Serif；Gateway 是界面而非正文，因此使用 Niphra Sans。

上游规范见 [Pi Roam 页面规范](../apps/roam/docs/page.md) 的 “The look: Elanor, tokens, Max's specs”。这些是维护时的对照来源，不是 Gateway 的运行依赖。

## 设计目标

1. **进入前后连续**：授权入口、会话条和 iframe 内 Pi Roam 共享画布、文字层级、蓝色语义和控件尺度，切换时不出现第二套品牌皮肤。
2. **安静、内容优先**：使用画布、文字、细边线和留白组织层级；不使用营销页卡片、渐变、插画或独立的测试阶段标签。
3. **身份由 VOS 负责，视觉由 Pi Roam 负责**：认证、票据、会话和退出仍由 Gateway 管理；Gateway 不伪装成 Pi Roam 的内部控件，也不把平台凭据交给 iframe。
4. **独立且可审计**：授权前不请求实例的 CSS、字体或脚本；需要的少量令牌和字体在 `ictrek.app` 内固定版本、随 Gateway 二进制发布。

## 颜色

浅色是默认值；深色跟随 `prefers-color-scheme: dark`。Gateway 在授权前不知道用户在 Pi Roam 内的个人主题偏好，因此不提供假的主题选择器，也不读取 iframe 存储。

| 用途 | 语义令牌 | 浅色 | 深色 |
| --- | --- | --- | --- |
| 页面画布 | `--semantic-color-background-canvas` | `oklch(99.14% 0 0)` | `oklch(22.27% 0 0)` |
| 次级表面 | `--semantic-color-background-surface` | `oklch(98.28% 0 0)` | `oklch(20.1% 0 0)` |
| 主文字 | `--semantic-color-text-primary` | `oklch(17.76% 0 0)` | `oklch(97.31% 0 0)` |
| 次文字 | `--semantic-color-text-secondary` | `oklch(48.15% 0 0)` | `oklch(74.2% 0 0)` |
| 信息与链接 | `--semantic-color-text-information` | `oklch(48.15% 0.075 231.49)` | `oklch(74.2% 0.077 231.49)` |
| 错误文字 | `--semantic-color-text-negative` | `oklch(48.15% 0.1571 25)` | `oklch(74.2% 0.1087 25)` |
| 主操作填充 | `--semantic-color-background-fill-primary` | `oklch(48.15% 0.075 231.49)` | 同左 |
| 主操作悬停 | `--semantic-color-background-fill-primary-hover` | `oklch(44.62% 0.0663 231.49)` | `oklch(51.65% 0.0828 231.49)` |
| 主操作按下 | `--semantic-color-background-fill-primary-active` | `oklch(41.07% 0.0571 231.49)` | `oklch(55.14% 0.0894 231.49)` |
| 主操作文字 | `--semantic-color-text-on-primary-fill` | `oklch(97.31% 0 0)` | 同左 |
| 次级边线 | `--semantic-color-border-secondary` | `oklch(91.41% 0 0)` | `oklch(39.29% 0 0)` |
| 主操作边缘 | `--semantic-color-border-edge` | `oklch(17.76% 0 0 / 0.1)` | `oklch(97.31% 0 0 / 0.12)` |
| 焦点光环 | `--semantic-color-focus-halo` | `oklch(56.88% 0.0921 231.49 / 0.35)` | `oklch(65.56% 0.0959 231.49 / 0.5)` |
| 幽灵悬停 | `--semantic-color-background-fill-ghost-neutral-hover` | `oklch(17.76% 0 0 / 0.08)` | `oklch(97.31% 0 0 / 0.08)` |

不要为 Gateway 新增独立品牌色。蓝色只承担主操作、信息、链接和焦点；错误使用 negative 语义，不借用品牌蓝。

浏览器栏颜色与 Pi Roam 保持一致：浅色 `#fcfcfc`，深色 `#1b1b1b`。

## 字体与层级

字体族：

```css
--semantic-font-family-ui: "Niphra Sans", "Helvetica Neue", "Arial", sans-serif;
```

Gateway 嵌入 Niphra Sans 的 Latin WOFF2 子集；中文由系统无衬线字体回退。字体文件及许可证位于 [p0/gateway/fonts](p0/gateway/fonts/)。

| 用途 | 字号/行高 | 字重 | 说明 |
| --- | --- | --- | --- |
| 入口标题 | 24px / 32px | 500 | 使用 `--semantic-typography-heading-app-4` |
| 主要正文 | 16px / 24px | 400 | 使用 `--semantic-typography-ui-primary` |
| 状态、会话条、辅助文字 | 14px / 20px | 400 | 使用 `--semantic-typography-ui-secondary` |
| 会话条标题 | 14px / 20px | 500 | 只提高字重，不新增字号层级 |

不把标题放大成营销 Hero，不使用全大写字母间距来制造独立的 Gateway 风格。Gateway 是产品流程的一部分，不是落地页。

## 间距、圆角与尺寸

使用 Pi 令牌中的代表值：

- 间距：4px、8px、16px、32px。
- 按钮内边距：纵向 4px、横向 8px。
- 内容最大宽度：`30rem`。
- 圆角：控件 `3px`；需要容器时使用 `6px`。
- 边框：常规 `1px`；键盘焦点光环 `3px`。
- 会话条高度：`44px`。
- 手机触控目标至少 `24 × 24px`；纯图标按钮默认不超过 `32 × 32px`。Gateway 当前只使用带文字按钮。

## 布局

### 授权入口

入口占满视口画布，不绘制卡片。内容块在视口内居中，文本和操作在块内左对齐：

1. 小型产品标识：`Vi Roam`。
2. 一个 24px 标题：说明下一步，例如“进入你的 Pi”。
3. 一段 16px 说明：说明使用 VOS 身份继续以及授权后打开什么。
4. 操作组：一个蓝色主按钮“使用 VOS 继续”，一个蓝色三级文字按钮“在新窗口打开”。
5. 状态行：初始为空；加载和错误时在原位出现，避免布局跳动。

内容块宽度不超过 `30rem`。窄屏只缩小外边距，不改变层级，不把主按钮改成整屏底部固定条。

### 进入后的会话条

iframe 出现前，外层显示一条 44px 的会话条：

- 背景使用 canvas，底部使用 1px 的 `border-secondary`；
- 左侧显示 `Vi Roam`，旁边以次文字说明 VOS 会话时限；
- 右侧是次文字颜色的幽灵按钮“退出工作台”；
- 窄屏隐藏时限说明，保留标题和退出按钮；
- iframe 高度固定为视口高度减去会话条高度。

这条栏明确属于 VOS 接入层，不复制 Pi Roam 的标题栏控件。它只通过画布、细边线和字体与原生页面衔接，避免出现双品牌或误导性的假控件。

## 状态与交互

- **初始**：主按钮可用；状态行为空。
- **检查连接**：主按钮禁用并降到 40% 不透明度；状态显示“正在检查工作台连接…”。
- **验证身份**：主按钮保持禁用；状态显示“正在验证 VOS 身份…”。
- **打开工作台**：状态显示“正在打开你的工作台…”，随后切换到会话条和 iframe。
- **连接失败**：状态使用 negative 颜色，给出域名解析与证书的排查动作；主按钮恢复可用。
- **授权失败**：状态使用 negative 颜色，提示核对 VOS 账号；主按钮恢复可用。
- **退出**：隐藏 iframe 和会话条，恢复入口；状态显示已退出，可重新进入。

规则：

- 加载中不新增 spinner、骨架屏或第二种进度组件；文字状态足够。
- 错误不弹原生 `alert`，在原状态行报告。
- 不使用固定 `sleep` 或人为延迟制造过渡。
- 只有点击主按钮或完成独立窗口回调时才进入授权流程。
- 状态行使用 `role="status"`，保持屏幕阅读器可感知。

## 键盘、对比度与降级

- 可交互元素按 DOM 顺序进入 Tab：主按钮、三级按钮；会话条显示后，退出按钮可聚焦。
- `:focus-visible` 使用 3px `focus-halo`，不依赖颜色变化作为唯一提示。
- 禁用按钮使用 40% 不透明度和 `not-allowed` 光标。
- 悬停只在 `(hover: hover)` 设备启用；触摸设备使用 active 反馈。
- `prefers-reduced-motion: reduce` 下移除按钮背景过渡。
- `forced-colors: active` 下使用系统 `ButtonText` 边框和 `Highlight` 焦点色。
- 深色模式由系统偏好切换；不读取或写入 Pi Roam 的实例存储。
- 入口页不展示 P0 阶段号、测试账号说明或证书配置长文；这些信息属于联调文档，失败时只给出可执行的简短错误。

## 实现边界

- [p0/gateway/gateway.css](p0/gateway/gateway.css) 是 Pi 语义令牌的最小本地快照。变量名保持与 `@earendil-works/design-tokens` 一致，便于逐项核对。
- Gateway 是独立的 Go 二进制，不引入 React、Elanor 运行时或上游构建链。它只复刻需要的语义，不复制 Elanor 的组件实现。
- Niphra Sans Latin 子集与许可证随 Gateway 发布；不要从实例 origin 预授权加载字体、CSS 或脚本。
- 令牌变更时同时更新本文件、`gateway.css` 和 Gateway 的静态资源测试；不要为此修改上游 Pi Roam。
- 样式放在独立 CSS 文件中，页面 CSP 使用 `style-src 'self'` 和 `font-src 'self'`；脚本仍由入口页内联完成认证状态机。

## 验收条件

1. 浅色、深色、窄屏和桌面宽度下，入口页只出现 Pi 画布、文字、蓝色主操作和状态行，不出现独立的深青色测试皮肤。
2. 点击“使用 VOS 继续”后，状态变化不引起内容跳动；授权完成后会话条与 iframe 同屏，外层栏不遮挡 Pi Roam。
3. 键盘可完成主操作、独立窗口入口和退出；焦点始终可见。
4. 连接失败、授权失败、退出后重新进入都有明确文字状态，按钮状态正确恢复。
5. 页面不请求实例的未授权资源；字体、CSS 和许可证都来自 Gateway 自身。
6. 变更只落在 `ictrek.app`，Pi Roam 上游源码和依赖锁文件保持干净。
