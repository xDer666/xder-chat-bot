# @xder/live2d-stage

角色形象（Live2D）渲染骨架：**代码进仓库，模型不进仓库**。换模型只需要换一份 descriptor，不改代码。

这一层存在的直接原因：现在用的占位模型（大肥鱼公皮）作者明确禁止重新分发，
模型文件永远不能进仓库，所以模型必须从本机路径加载；将来换成可开源模型时，只换 descriptor。

---

## 1. 包结构

```
packages/live2d-stage/
├─ package.json              # @xder/live2d-stage，依赖只做声明（peer，可选）
├─ tsconfig.json             # 仅类型检查（noEmit）
├─ tsconfig.demo.json        # demo 构建，产物到 demo/.build/（已 gitignore）
├─ .gitignore                # 兜底：模型文件后缀一律进不了仓库
├─ README.md
├─ src/
│  ├─ types.ts               # CharacterModelDescriptor + 运行时最小契约
│  ├─ errors.ts              # 错误码 + 中文说明 + 修复建议
│  ├─ runtime.ts             # pixi / pixi-live2d-display / Cubism Core 的获取与检查
│  ├─ loadModel.ts           # 校验描述→授权判定→路径解析→资产探测→加载模型
│  ├─ stage.ts              # 框架无关舞台：mount/playIdle/setExpression/focus/dispose
│  ├─ safeDestroy.ts         # 幂等销毁（舞台与调用方都可能想清理同一个模型）
│  ├─ index.ts               # 桶导出
│  └─ descriptor.example.json
└─ demo/
   ├─ index.html             # 验证页（不含 Cubism Core，运行时注入）
   ├─ main.ts                # 验证页入口，状态挂在 window.__live2dStage
   └─ serve.mjs              # 零依赖本地服务：演示「本机模型目录 → 网页可达地址」的接法
```

## 2. 依赖：只声明，不安装

`package.json` 把两个运行时依赖写成 **可选 peer**，并且不引入任何新安装：

| 包 | 版本 | 角色 |
| --- | --- | --- |
| pixi.js | 7.4.3 | 渲染器（UMD `PIXI` 全局或打包器引入） |
| @sekai-world/pixi-live2d-display-mulmotion | 0.5.1 | Cubism 4 模型加载（`PIXI.live2d.Live2DModel`） |

为什么是 optional peer 而不是 dependencies：

- 主应用（apps/web）现在不接这个包，装进来只会污染安装树；
- 本包的源码**没有** `import 'pixi.js'` 这类裸依赖，运行时从 `window.PIXI` 或显式传入的 `runtime` 拿；
 - 将来 apps/web 接入时，由 apps/web 自己把 pixi 7.4.3 + @sekai-world/pixi-live2d-display-mulmotion 0.5.1 固定下来。

为什么不用官方的 `pixi-live2d-display`：0.4.0 把单张 render texture 的裁剪遮罩上限写死在
`ClippingMaskMaxCountOnDefault = 36`，而大肥鱼模型需要 **49** 个裁剪遮罩上下文。超出上限的部分静默失败，
其中一个正片叠底（multiply）drawable 因此采到黑色，表现为**两眼之间出现一块黑方块（鼻子缺陷）**。
`@sekai-world/pixi-live2d-display-mulmotion@0.5.1` 把上限提到 999，49 个上下文全部布局成功，缺陷消失；
缺陷消失后，同一模型同一姿态下有 99.92% 的像素与 0.4.0 基线逐像素一致，剩下 0.08% 的差异全部落在鼻周脸部
（就是缺陷本身被去掉的地方，多数是 ±12/255 的细微差值）。它有 0.5 的 API 变化（`autoInteract` 已拆成
`autoHitTest` / `autoFocus`，本包已按新写法传参），并要求 pixi 7。

> ⚠️ 根目录 `package-lock.json` 里这个 workspace 的条目还停在**迁移前**的 peer（`pixi.js 6.5.10` /
> `pixi-live2d-display 0.4.0`，约第 4550 行 `packages/live2d-stage` 块）。本轮按要求没有在仓库根跑 `npm install`，
> 所以没有自动重写它，`npm ci` 会因此报 lockfile 不同步。修法是单独安排一次依赖同步：
> 在仓库根执行 `npm install --package-lock-only`（或一次普通 `npm install`）后提交新的 lock。
> 本包的代码与 demo 不依赖这次同步：运行时脚本走 CDN 或自托管副本。

## 3. 模型放在哪

**永远不要**把 `.moc3` / `.png` / `.motion3.json` / `.exp3.json` / `.model3.json` 复制进仓库。
模型统一放在本机：

```
%LOCALAPPDATA%\XDerChatBot\models\
├─ arch-chan.descriptor.json          # 描述文件（可以进仓库的只有示例，不放真实署名/路径）
├─ dafeiyu.descriptor.json
├─ dafeiyu\                           # 模型本体（作者禁止再分发的那个，只在本机）
│  ├─ 大肥鱼.model3.json
│  ├─ 大肥鱼.moc3
│  ├─ 大肥鱼.4096\texture_00.png …
│  └─ 使用须知.txt
└─ …
```

`descriptor` 与模型可以放在任意位置（`rootPath` 指过去就行），上面的布局只是建议。
包内 `.gitignore` 额外兜底：即使有人手滑把模型拷进 `packages/live2d-stage/`，也提交不上去。

## 4. descriptor 字段

```jsonc
{
  "schemaVersion": 1,                       // 可选，便于将来迁移
  "id": "arch-chan",                       // 必填，稳定 id（缓存 / 配置 / 日志）
  "name": "Arch-chan",                     // 必填，展示名
  "attribution": {                          // 必填，署名（UI 必须展示）
    "author": "原作者 / 版权方",             // 必填
    "source": "来源站点或作品名",            // 必填
    "url": "https://…",                    // redistributable=false 时必填
    "note": "原画 / 建模分别是谁"            // 可选
  },
  "license": "CC0-1.0",                    // 必填：SPDX 字符串，或 { spdx, text, url }
  "redistributable": false,                 // 必填，必须显式写 true/false
  "rootPath": "%LOCALAPPDATA%\\XDerChatBot\\models\\dafeiyu",  // 必填，本机绝对路径或 http(s) 基址
  "manifest": "大肥鱼.model3.json",          // 必填，相对 rootPath
  "serveUrl": "/live2d-models/dafeiyu/",    // 可选，网页端可达基址（桌面壳 / 本地服务注入）
  "idleMotion": "Idle",                    // 可选，待机组名或 { group, index }
  "expressions": ["blush", { "name": "angry", "file": "angry.exp3.json" }], // 可选，UI 白名单
  "fallbackImage": "preview.png",          // 可选，相对 rootPath 的静态兜底图
  "notes": "自由备注"                         // 可选
}
```

校验规则（违反时抛 `CharacterModelError`，见第 8 节）：

- `id` / `name` / `rootPath` / `manifest` 必须是非空字符串；
- `redistributable` **必须显式**写 `true` 或 `false`（缺失即报错，绝不给默认值）；
- `license` 至少给出 SPDX 或自定义文本；
- `attribution.author` / `attribution.source` 必填；
- `attribution.url` 在 `redistributable: false` 时必填（否则「本机加载 + 署名」就无法溯源）。

## 5. `redistributable` 的含义

它回答的是**「这个模型能不能跟着产品一起发出去」**，不是「能不能在本机用」。

| `redistributable` | `usage: 'local'`（默认） | `usage: 'published'` |
| --- | --- | --- |
| `true` | 允许 | 允许 |
| `false` | **允许**，但要求完整署名；返回的 `attribution.required = true`，UI 必须显示来源 | **拒绝**，抛 `E_LICENSE_NOT_REDISTRIBUTABLE` |

使用规则：

1. 桌面 / 本机自用一律传 `usage: 'local'`（默认值）；
2. 打包、上架、对外托管之前，调用方必须改成 `usage: 'published'`；
3. 发布流水线可以再兜一层：

```ts
import { assertModelCanBePublished } from "@xder/live2d-stage";
for (const descriptor of descriptorsForRelease) assertModelCanBePublished(descriptor); // 不可再分发的模型在这里就该失败
```

4. 界面要求：只要 `attribution.required === true`，就必须把 `attribution.text`（作者 + 来源 + 授权）显示出来，
不能藏在折叠面板里。demo 的署名条就是这个规范的最小实现。

### 大肥鱼（现占位模型）的实际判定

`使用须知.txt` 里明确写着「禁止擅自重新分发模型文件」「使用本模型进行公开内容创作时，请注明模型来源及制作人员」。
因此它的 descriptor 必须是：`redistributable: false` + `attribution.url` + 完整作者信息。
本仓库里只有它的 descriptor 结构示例，没有、也不会有它的模型文件。

## 6. 以后换成可开源模型，要改哪几处

1. **新增一份 descriptor**（`%LOCALAPPDATA%\XDerChatBot\models\<new-id>.descriptor.json`）：
   把 `id` / `name` / `attribution` / `license` / `rootPath` / `manifest` 换成新模型；
2. 把 `redistributable` 设为 `true`（开源模型才能这样写），并把 `license` 填成真实 SPDX（如 `CC0-1.0`、`MIT`）；
3. 需要的话调整 `idleMotion` / `expressions` / `fallbackImage`（都只影响这一个模型的展示）；
4. 把应用配置里「当前使用的模型 id」从旧 id 改到新 id；
5. 如果新模型要随产品分发，把它放进发布产物的模型目录，并同步 `serveUrl`（网页端可达路径）。

**不需要改的**：`src/` 下任何代码、舞台实现、pixi 版本、错误处理。这就是这层骨架的意义。

## 7. 浏览器怎么拿到本机模型

浏览器没有权限直接读 `E:\…` 或 `%LOCALAPPDATA%`。三种合法接法（任选其一）：

```ts
// ① descriptor 里写 serveUrl（推荐：描述文件自解释）
{ "rootPath": "%LOCALAPPDATA%\\XDerChatBot\\models\\dafeiyu", "serveUrl": "/live2d-models/dafeiyu/" }

// ② 调用时给 pathToUrl 钩子（由服务层决定路由规则）
await loadCharacterModel(descriptor, {
  pathToUrl: (dir) => `/live2d-models/${descriptor.id}/`,   // dir 是展开后的本机绝对路径
});

// ③ 页面本身是 file:// 打开时，自动转成 file:// URL（仅桌面壳/本地调试可用）
```

对应的服务端只需要一条静态路由（示例，Go）：

```go
modelsDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "XDerChatBot", "models")
mux.Handle("/live2d-models/", http.StripPrefix("/live2d-models/",
  http.FileServer(http.Dir(modelsDir)), // 只读，别开目录列举之外的写能力
))
```

注意：这条路只服务「本机自己」，**不要**把它挂到局域网可访问的接口上（等于把不可再分发的模型对外提供下载）。

地址解释规则（`resolveModelBaseUrl`）：

| 写法 | 含义 |
| --- | --- |
| `http(s)://…` | 直接当 URL |
| `C:\…` / `C:/…` / `\\server\…` | 本机路径：走 `pathToUrl` 或 `file://` 页面，否则报 `E_ROOT_PATH_NOT_SERVABLE` |
| `/…`（`serveUrl` / `?root=` 覆盖值） | 站内绝对 URL |
| `/…`（`rootPath`） | Node 里是本机路径；浏览器里是站内绝对 URL |
| `./…` / `…` | 相对描述文件（`descriptorUrl`）或当前页面解析，`%VAR%` 在浏览器里展开不了会直接报错 |

## 8. 错误处理清单

所有可预期失败都抛 `CharacterModelError`，带 `code`（英文机器码）、中文 `message`、中文 `hint`（怎么修）和 `detail`。
UI 用 `describeError(error)` 直接拿到 `{ code, message, hint, detail }`。

| code | 什么时候 | 处理建议 |
| --- | --- | --- |
| `E_DESCRIPTOR_INVALID` | 字段缺失 / 类型错误 / JSON 结构不对 | 对照 `src/descriptor.example.json` 修字段 |
| `E_DESCRIPTOR_FETCH` | descriptor 的 URL 打不开 | 检查地址与服务是否在跑 |
| `E_LICENSE_MISSING` | 没有 `license` | 补 SPDX 或自定义授权文本 |
| `E_ATTRIBUTION_MISSING` | 没有作者/来源；或不可再分发却缺 `attribution.url` | 补署名信息 |
| `E_LICENSE_NOT_REDISTRIBUTABLE` | `redistributable:false` 却按 `published` 用 | 改回 `local`，或换可开源模型 |
| `E_ROOT_PATH_MISSING` | `rootPath` 为空；浏览器里无法展开 `%VAR%` | 写完整路径，或用 `pathToUrl` 映射 |
| `E_ROOT_PATH_NOT_SERVABLE` | 浏览器拿到本机绝对路径但没有映射手段 | 用 `serveUrl` / `pathToUrl` / file:// 页面 |
| `E_MODEL_ROOT_MISSING` | 模型目录网络不可达 / 403 / 401 | 检查静态路由与权限 |
| `E_MANIFEST_MISSING` | `model3.json` 404，或静态服务返回 HTML | 核对文件名（空格/中文/大小写）与静态路由 |
| `E_MANIFEST_INVALID` | 清单不是 JSON / 缺 `FileReferences.Moc` / `Textures` 为空 | 用 Cubism Viewer 重新导出 |
| `E_MOC3_MISSING` | moc3 缺失或返回 HTML | 补 `.moc3`，检查路径 |
| `E_TEXTURE_MISSING` | 贴图缺失（会列出缺哪几个） | 补齐贴图，注意子目录名 |
| `E_CUBISM_CORE_MISSING` | 没加载 Cubism Core（`Live2DCubismCore` 未定义） | 先加载官方 core 脚本，再加载 pixi-live2d-display |
| `E_RUNTIME_MISSING` | 没有 pixi / pixi-live2d-display；脚本加载失败；无 WebGL | 用 `loadRuntimeFromScripts` 注入或传入 `runtime` |
| `E_MODEL_LOAD_FAILED` | pixi-live2d-display 内部加载失败 | 看 `detail.reason`，多半是 moc3/贴图损坏或 Cubism 版本不符 |
| `E_STAGE_ALREADY_MOUNTED` | 同一个舞台 mount 两次 | 先 `dispose()` 再新实例 |
| `E_STAGE_NOT_MOUNTED` | 未 mount 就调渲染方法 | 先 `mount(container)` |
| `E_STAGE_DISPOSED` | `dispose()` 之后再用 | 重新创建舞台 |
| `E_EXPRESSION_UNKNOWN` | 模型没有这个表情 | 从 `loaded.expressions` 里取可用名字 |
| `E_EXPRESSION_UNAVAILABLE` | 表情文件缺失 | 补 `exp3.json` 或从 descriptor 白名单移除 |
| `E_EXPRESSION_FAILED` | 设置表情返回 false | 检查 exp3 与模型参数是否匹配 |

> 待机动作启动失败**不抛错**：`playIdle()` 会降级为程序化待机并返回 `'procedural'`，同时写一条日志。
> 这是有意的取舍——模型没有动作不该让整个形象加载失败。

其中「缺表情 / 缺动作 / 缺物理 / 缺兜底图」这类**不阻塞模型加载**的问题不会抛错，
改为写进 `loaded.warnings`（同时会把该表情标记 `available: false`，`setExpression` 调用时才给明确错误）。

## 9. demo 怎么跑

demo 故意**不把 Cubism Core 放进仓库**（那是 Live2D 的专有 SDK 文件，不能提交）。

```powershell
# 1) 构建 demo（只调用根目录已有的 tsc，不安装任何新依赖）
npm run build:demo --workspace @xder/live2d-stage

# 2) 起本地服务（零依赖，只监听 127.0.0.1）
node packages/live2d-stage/demo/serve.mjs --port 4319

# 3) 打开它打印出来的地址
#    http://127.0.0.1:4319/demo/index.html?descriptor=/descriptors/arch-chan.descriptor.json
```

`demo/serve.mjs` 顺便演示了第 7 节说的接法：它读 `%LOCALAPPDATA%\XDerChatBot\models\<id>.descriptor.json`，
**在返回时注入 `serveUrl: "/models/<id>/"`**，再把 `/models/<id>/…` 映射到 `rootPath` 指向的本机目录。
所以页面里不需要 `?root=`，描述文件本身也不用改。

如果不想用这个脚本，也可以用任意静态服务，只要把三个来源拼成同源即可：

```text
packages/live2d-stage/demo              → /demo/
你下载的 pixi / cubism core 副本        → /vendor/
描述文件（含 serveUrl 或配 ?root=）      → /descriptors/
模型目录（rootPath 指的地方）            → /models/<id>/
```

脚本来源三种方式，优先级从高到低：

1. URL 参数（`?core=` / `?pixi=` / `?live2d=`）— 本地自己下载的副本；
2. `loadRuntimeFromScripts({ core, pixi, live2d })` 显式传入；
3. 默认官方 CDN：
   - Core：`https://cubism.live2d.com/sdk-web/cubismcore/live2dcubismcore.min.js`（**自己去下载，不入库**）
   - pixi：`https://cdn.jsdelivr.net/npm/pixi.js@7.4.3/dist/pixi.min.js`（v7 的 UMD 在 `dist/` 根目录，**没有** `browser/` 子目录）
   - live2d：`https://cdn.jsdelivr.net/npm/@sekai-world/pixi-live2d-display-mulmotion@0.5.1/dist/cubism4.min.js`

URL 参数一览：

| 参数 | 含义 |
| --- | --- |
| `descriptor` | 必填，descriptor 的地址 |
| `root` | 覆盖 `rootPath`（把本机路径换成静态服务路由） |
| `core` / `pixi` / `live2d` | 覆盖三个脚本地址 |
| `motion=on` | 忽略系统「减少动态效果」，强制播放 |

页面把状态挂在 `window.__live2dStage`：`status`（`idle/loading/ready/error/disposed`）、`error`、`warnings`、`log`、
`stage`、`loaded`、`stats()`，方便自动化断言。

## 10. 舞台 API

```ts
const stage = new Live2DStage({ runtime, model, expressions, idleGroup });
await stage.mount(document.querySelector("#stage")!); // 建 canvas、适配尺寸、起 rAF
await stage.playIdle();        // 'motion' | 'procedural' | 'off'
await stage.setExpression("blush"); // null = 恢复默认
stage.focus(0.5, 0.2);         // 归一化坐标，看向头部
stage.stats;                   // { frames, fps, idleMode, ... }
stage.dispose();               // 停 rAF/事件/观察器/动作，销毁纹理与渲染器，移除 canvas
```

设计要点：

- **不依赖 React / Vue**：只吃一个容器元素和一个已加载模型；
- **自己驱动 rAF**：pixi 的 ticker 被停掉（`autoStart:false`），渲染循环由 `requestAnimationFrame` 控制，方便限帧与销毁；
- **尊重 `prefers-reduced-motion`**：命中时只渲染静帧、待机返回 `'off'`，并监听该媒体查询实时切换；
- **dispose 彻底**：`cancelAnimationFrame`、`ResizeObserver.disconnect`、媒体查询监听、`stopAllMotions`、
  模型与纹理销毁、`app.destroy`、canvas 移除并把宽高归零，重复调用安全；
- **模型没有待机动作时不静默**：退化为程序化轻微摆动（呼吸 + 视线偏移），并返回 `'procedural'`。
- **playIdle 先停动作再起**：0.5 起 `motionManager` 会在 `update()` 里自动起一次 idle 动作，而它的
  `startRandomMotion()` 会跳过「已经在播」的候选，直接再调一次会返回 `false`、被误判成「模型没有待机动作」。
  所以 `playIdle()` 会先 `stopAllMotions()` 再启动，保证返回 `'motion'`。

## 11. 验证记录（2026-12-26）

验证方式：Playwright（chromium，`channel: 'msedge'`，软件渲染 WebGL）跑 demo 页面，**34/34 项通过**。

| 用例 | 模型 | 结果 |
| --- | --- | --- |
| mount + playIdle（无动作模型 → 程序化待机）+ 逐帧变化 + 缺表情告警 | `arch-chan`（CC0，本机 `E:\Codes\_tmp\arch-chan\Live2D`） | 通过 |
| dispose 彻底清理（canvas 移除、帧数冻结、之后调用报错） | 同上 | 通过 |
| playIdle 走模型自带 `Idle` 动作 + `setExpression` + `focus` + 不可再分发署名徽标 | `whale c_0120`（示例模型，本机 `E:\Codes\_tmp\arch-chan\whale`） | 通过 |
| 13 个错误码逐条触发（缺 Core / 发布拦截 / 本机路径 / 缺 license / 缺署名 / 缺清单 / 清单坏 / 缺 moc3 / 缺贴图 / 目录不可达 …） | 合成描述 + 临时 fixture | 通过 |
| 默认 CDN 脚本路径（不带 `?core/?pixi/?live2d`） | `arch-chan` | 通过 |
| `demo/serve.mjs`（服务端注入 `serveUrl`，页面不需要 `?root=`） | `arch-chan` | 通过 |

截图：`E:\Codes\_tmp\live2d-stage-demo.png`（arch-chan）、`E:\Codes\_tmp\live2d-stage-demo-whale.png`（whale + `blush` 表情）。
验证脚本与临时 fixture 放在 `E:\Codes\_tmp\live2d-stage-verify\`（临时产物，不入库）；模型全程没有进入仓库。

### 11.1 渲染栈迁移验证（2026-12-26，pixi 7 + mulmotion 0.5.1）

目的是确认鼻子缺陷真的修好、且没有引入新的渲染问题。验证页直接加载本包 `src/` 的编译产物（不是另写一份渲染代码），
模型用 `dafeiyu.2048.model3.json`，`pixi.js@7.4.3` 与 `@sekai-world/pixi-live2d-display-mulmotion@0.5.1` 的 UMD 走本地副本。

| 项 | 结果 |
| --- | --- |
| 鼻子黑块（6× 放大图上 160×160 设备像素窗口，`max(R,G,B)<60` 的比例） | 迁移前 **48.375%**（12384 px）→ 迁移后 **0.000%**（0 px） |
| 全图近纯黑像素 | 0.3017% → 0.2947% |
| 全图像素差异 | 0.079%（3798 px），bbox 264×361 全在脸部鼻周；其中 132 px 是完全黑→正常，其余多为小差值（中位 12/255） |
| 连续 40 帧动画的 `[CSM]` 报错 | **0** 条（含 `[CSM][E]` 级别） |
| Idle 动作 | `playIdle()` 返回 `'motion'`（组 `Idle`），相隔 900 ms 的两帧有 22015 px 差异 |
| 表情 | `兔牙` / `脸红` / `圈圈眼` 三个都应用成功并截图 |
| dispose | canvas 从 DOM 移除（canvas 数 0）、帧数冻结（1500 ms 内不再增长）、之后调用抛 `E_STAGE_DISPOSED` |
| 控制台 | 除 Cubism Core 的 `[CSM][I]` 初始化日志外无 `[CSM]` 报错，也没有 `autoInteract` 废弃告警 |

证据与脚本：`E:\Codes\_tmp\renderer-verify\`（`out/static-baseline.png`、`out/static-mulmotion.png`、
`out/nose-window-compare.png`、`out/defect-region-compare.png`、`out/full-compare.png`、`out/analysis.json`、
`out/verify-result.json`）。临时产物不入库。

## 12. 已知限制 / 未验证项

- 只支持 Cubism 4（`.model3.json` + `.moc3`）；Cubism 2（`model.json`）没有适配。
- 资产探测会用 HEAD 请求逐个确认文件（一个模型几十个请求）；`skipProbe: true` 可跳过，代价是错误变成运行时才发现。
- 本包没有单元测试，也没有接入 CI；验证方式是 demo 页面 + Playwright 冒烟（见提交说明）。
- 根 `package-lock.json` 未同步（没有执行安装），需要一次单独的依赖同步。
- 迁移后只验证了大肥鱼一个模型：其它模型（尤其是用了多张 render texture 的）需要各自的回归。
- 迁移验证跑在 SwiftShader 软件 WebGL 上；遮罩容量属于渲染器逻辑，与显卡无关，但个别 AA / 混合的像素差异可能与真机不同。
