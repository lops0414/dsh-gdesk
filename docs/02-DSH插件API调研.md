# DSH / cordis 插件 API 调研（决定 Go 侧架构的依据）

> 运行环境：DSH Desktop `0.2.2-rc.1`（`resources/app.asar/dsh`），Web GUI `http://127.0.0.1:52546`，profile `desktop`。
> 依据：插件开发 skill、`app.asar` 内已安装包源码、`cordis_inspect_query` 实时查询（Tool/Service/Config/Slots）。
> 只记录与本项目决策相关的部分。

---

## 1. 插件形态与生命周期

一个 persistent 插件 = 工作区里的 npm 包目录，由 `plugin_manager install_bundle` 装进当前 profile：

```
package.json      name/version/type=module/exports/dsh{ bundle.patch, client? }
cordis.patch.yml  - insert: [{ id, name, config }]
index.js          export const name / inject / apply(ctx, config)（宿主半）
client.js         window.__ModuleLoader__.load({ id, factory })（浏览器半，可选）
```

- `apply(ctx, config)` 同步/异步均可；返回 `void` 或 `Promise`。
- `inject` 声明所需 Service（如 `['tools','computerUse']`）；缺失时插件不会被激活。
- 资源注册走 `ctx.effect(() => cleanup)`；销毁走 `ctx.on('dispose', fn)`。
- 宿主半是**普通 ESM**，无需打包；只有浏览器半要遵守 `__ModuleLoader__` 协议。

## 2. 工具注册（模型可见工具面）

依据 `@deepseek-ai/dsh-tool-todo/lib/index.js`（当前版本随包发布的真实实现）：

```js
import { defineTool } from '@deepseek-ai/dsh-tools';
const inject = ['tools'];
function apply(ctx, config) {
  ctx.tools.register(defineTool({
    name: 'todo_write',
    description: '...',
    parameters: { todos: { type: 'array', required: true, items: { ... } } },   // author schema
    output: {
      schema: { type: 'object', additionalProperties: false, properties: { ... } },
      render: (_args, value) => [{ type: 'text', text: '...' }],
    },
    execute(args, exec) { return Promise.resolve(value); },   // value 必须匹配 output.schema
  }));
}
```

要点（与原版 `lib/index.js` 写法的差异）：

| 项 | 原版（v0.2.0 写法） | 当前 DSH 已验证写法 | 结论 |
| --- | --- | --- | --- |
| parameters | 裸 JSON Schema：`{type:'object',properties:{x:{type:'string'}},required:['x']}` | author schema：每个属性带 `required:true`，根节点不写 `required` 数组 | Phase 2 以 `defineTool` + author schema 为准；裸 schema 是否仍被接受需实测 |
| output | `{schema:{type:"object"}, render}` | 同上，但 `schema` 建议显式 `additionalProperties:false` | 保持"一行 JSON 文本"给模型 |
| execute | `async (p) => supervisor.call(...)` | `execute(args, exec)` | 一致 |

工具名限制：DeepSeek function-name 契约 —— `[A-Za-z0-9_-]`，**≤64 字符**。`vdesk_desktop_create`（19）等全部安全。

## 3. 面板注册（Web UI）

依据插件 skill `references/ui-plugin.md`、模板 `templates/decoration/*`，以及实时 `Slots.listSubTree`：

`package.json`：

```json
"dsh": {
  "bundle": { "patch": "./cordis.patch.yml" },
  "client": { "platform": "web", "immediately": true, "inject": ["@deepseek-ai/dsh-client-ui-conversation"] }
},
"exports": { ".": "./index.js", "./client": "./client.js" }
```

`client.js`：

```js
window.__ModuleLoader__.load({
  id: '@local/my-plugin',
  factory(require) {
    const React = require('react');
    return {
      inject: ['slots', 'locale'],
      apply(ctx) {
        ctx.effect(() => ctx.locale.register('ns', { zh: {...}, en: {...} }));
        ctx.slots.inject('shell.overlay', () => ctx.slots.register(
          { name: 'shell.overlay', id: 'my-plugin', order: 5 }, Component));
      },
    };
  },
});
```

实时查询确认：

- `shell.overlay` 存在，`kind: list`，`scope: root`，`replaceRisk: none`，registration = `{ id (必填), order?, label? }`；purpose 明确是"Frame-wide floating layer… click-through，条目自己开 pointer-events"。
- 已有 occupant 16 个（`context-menu`、`chat.quota-notice`、`schedule.delete-toast` …），**新增 id 是并列追加**，不会顶掉别人。
- 组件通过 props 拿到 `t`（locale）与一批 `use*` hooks；原版 `({ t })` 用法仍然成立。
- 浏览器半的产物由 Host 的 `clientModules` 服务按 `dsh.client` 扫描并注入 index；改 `client.js` 后需要重新安装/刷新页面（HMR 仅在 `pnpm run dev:web` 时生效，本会话不适用）。

## 4. 子进程托管的两条路

### 4.1 插件自己 spawn（原版做法）

宿主半用 `node:child_process.spawn` 拉起任意可执行文件，自己维护 stdio 协议。完全自由：进程参数、协议、生命周期、重启策略都由插件决定。原版即走这条。

### 4.2 MCP stdio（配置型 bundle，全 Go 的候选）

`@deepseek-ai/dsh-mcp-client` 支持 `transport: "stdio"`，配置型 bundle（无 JS 入口）即可：

```yaml
- insert:
    - id: vdesktop-mcp
      name: '@deepseek-ai/dsh-mcp-client'
      config:
        serverName: vdesktop
        transport: stdio
        command: 'C:\...\dsh-vdesk.exe'
        args: ['mcp']
        cwd: '...'
        failOnStartupError: true
```

实测（读 `dsh-mcp-client/lib/index.js`）确认：

- 工具公开名 = **`mcp__<serverName>__<rawName>`**，超 64 字符或含非法字符会再拼 12 位 SHA-256 后缀；
- 子进程环境是 `scrubbedParentEnv()`（凭据形状与过期 `DSH_*` 变量会被剔除）；
- 工具列表会在服务端变更时重同步；
- MCP 的图像内容会被转成 DSH attachment（支持 png/jpeg/webp/gif），即截图可以**直接回给模型**，不必落盘。
- 反过来，**MCP 无法注册 Web 面板**，也无法调用 `ctx.tools`/`ctx.computerUse` 之外的宿主能力。

## 5. 结论（对架构的约束）

1. **"全 Go、完全跳过 TS" 做不到**：面板必须是 `dsh.client` 浏览器模块，由 Host 按 `package.json` 的 `dsh.client` 扫描注入；Go 进程无法替代这一步。
2. **面板与工具可以拆成两条独立通道**：工具走 MCP（零 JS），面板走最小 client 模块。但代价是工具名变成 `mcp__vdesktop__vdesk_*`，与原版 `vdesk_*` 不再 1:1，且 MCP 工具结果被包成 content block，返回 JSON 文本的形态也会变。
3. **保留原名的最小 TS 壳是可行的**，且正好落在"零逻辑胶水"定义内：`index.js` 只做 `defineTool` × 12 + `supervisor.call(method, params)`，不碰任何 Win32/窗口逻辑；所有实现都在 Go。
4. 因此推荐 **架构 A**：Go sidecar（全部 Win32 + 抓帧 + 输入 + HTTP 帧数据面 + 孤儿清扫）+ 最小 JS 宿主壳（12 个工具转发、启动/停止 sidecar、启动时 sweep）+ 最小 JS 浏览器面板（canvas 渲染与坐标换算，属于前端资源）。