# dsh-gdesk —— dsh-vdesktop 的 Go 重写版

`dsh-vdesktop`（[原仓库](https://github.com/jafewff/dsh-vdesktop)）的 1:1 功能对等复刻，代号 **dsh-vdesktop-go**。

- 所有 Win32 桌面操作、进程管理、截图/缩放/编码、输入模拟、孤儿清扫、HTTP 帧数据面全部在 Go 里实现；
- TS/JS 只有零逻辑胶水：`plugin/index.js` 注册 12 个 `vdesk_*` 工具并转发 JSON-RPC，`plugin/client.js` 挂载 Web 面板；
- 只依赖 Go 标准库 + `golang.org/x/sys/windows`；`CGO_ENABLED=0` 单 exe；无第三方 Win32 封装、无 Python。

> **术语**：这里的“虚拟桌面”是 Win32 **`HDESK`**（`CreateDesktopW`，同一窗口站里的隐藏桌面），
> **不是** Task View（Win+Ctrl+←/→）里的虚拟桌面。所以它不出现在任务视图，也不会被 DWM 合成；
> 这正是 DXGI Desktop Duplication / WGC 抓不到它的原因（详见 [交接文档](docs/04-交接文档.md) §3.0、§5.1）。

## 文档

- [原版功能清单](docs/00-原版功能清单.md)
- [复刻对照表（最终版）](docs/01-复刻对照表.md)
- [DSH 插件 API 调研](docs/02-DSH插件API调研.md)
- [自测报告](docs/03-自测报告.md)
- [交接文档（新会话必读）](docs/04-交接文档.md)
- [新会话接力 Prompt](docs/05-接力prompt.md)

## 构建

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1
```

产物：

- `plugin/bin/dshv-desktop.exe` —— Go sidecar（8 MB，静态，注入 `commit/buildTime`）
- `build/dshv-testgui.exe` —— 端到端用的 Win32 测试程序（EDIT + BUTTON + STATIC）

> 注意：`build/` 下**只有** `dshv-testgui.exe`，没有 `dshv-desktop.exe`。所有自测、演示、手工命令
> 都直接用 `plugin\bin\dshv-desktop.exe`，避免踩到残留的旧二进制。

## 安装到 DSH

1. 构建（见上）。
2. 在 DSH 里安装工作区 bundle：

   ```
   plugin_manager install_bundle  target=D:\contribute\dsh-gdesk\plugin
   ```

   或从 DSH 的插件管理界面选择本目录。安装结果为 `application: applied`。
3. 刷新 DSH Web GUI 页面；会话页签行出现 **「映幕」**（顺序：对话 / 轨迹 / 映幕）。它就是一个整页的
   虚拟桌面画面，不再有输入栏旁的启动按钮，也没有浮层弹窗。

## 使用

- Agent 侧：`vdesk_desktop_create` → `vdesk_screenshot` / `vdesk_click` / `vdesk_type` / `vdesk_read_text` / `vdesk_zoom` → `vdesk_desktop_close`；孤儿桌面用 `vdesk_orphan_sweep`。
- 面板侧：切到 **「映幕」** 页签 → 选择桌面 → **WebSocket 推流**实时画面 → 点击即真实输入
  （帧坐标映射为桌面坐标后 `PostMessage`）→ 底部输入栏可追加写入；左下角可调出本地"开始菜单"。
- 性能：窗口位图缓存 + 输入驱动脏帧 + 服务端推流（`/vdesk/stream`）。静态画面约 1ms/帧（58fps 推流、
  不重复编码），小窗口变化帧约 28ms，记事本大窗口约 47ms（PrintWindow 像素量是大头）。
  隐藏桌面不进 DWM 合成，所以 DXGI Desktop Duplication / WGC 抓不到它（详见 docs/04 §5.1）。
- 单实例：sidecar 按 `--instance-key`（插件默认 `plugin`）持有命名互斥量；默认**告警放行**
  （`plugin_manager remove_bundle` 不会 dispose 活动插件，旧 sidecar 会活得比插件久），
  `--require-single-instance` 才以 exit 75 拒绝第二个实例。
  `GET /vdesk/version` 返回 `commit/buildTime/pid/port/instanceKey`，面板探测 8790–8799 后
  **按构建时间挑最新实例**，并在标题栏显示 `commit :port`（多实例时显示 `⚠ … ×N`）。

## 自测

```powershell
# Go 端到端（10 步）
.\plugin\bin\dshv-desktop.exe --selftest `
    --selftest-exe (Resolve-Path .\build\dshv-testgui.exe).Path `
    --selftest-out .selftest\clean2

# 打包二进制 + 面板端点（8 项）
node scripts\smoke.mjs

# Windows 11 记事本 100 汉字（6 项）
node scripts\notepad-test.mjs

# 单实例锁 + /vdesk/version 握手（10 项）
node scripts\instance-test.mjs

# 面板端口选择算法（7 项，Node 里跑真实的 client.js 探测逻辑）
node scripts\client-probe-test.mjs

# 面板页签注册契约（8 项：conversation.view / vdesk-screen / order=100，且无输入栏按钮）
node scripts\client-view-test.mjs

# 清理孤儿桌面
.\plugin\bin\dshv-desktop.exe --sweep
```

## 目录

```
cmd/dshv-desktop/     sidecar：CLI / JSON-RPC / 帧服务 / 心跳 helper
cmd/dshv-testgui/     Win32 测试程序
internal/win32/       user32/gdi32/kernel32 绑定（LazyProc）
internal/winproc/     窗口/进程辅助（含任务栏配置）
internal/desktop/     HDESK 会话、进程启动、清扫、心跳
internal/capture/     PrintWindow 合成、缩放、PNG/JPEG
internal/input/       输入链、窗口/标题栏/任务栏语义
internal/frameserver/ /vdesk/* HTTP 数据面
internal/rpc/         行分隔 JSON-RPC 2.0
internal/selftest/    端到端自测
plugin/               DSH 插件包（JS 壳 + 面板 + sidecar exe）
docs/                 调研、对照表、自测报告
scripts/              build.ps1、smoke.mjs
```

## 与原版的关键差异

见[复刻对照表](docs/01-复刻对照表.md)第 10–11 节。要点：

- 面板点击复刻原版（坐标 → PostMessage），**没有** OpenInputDesktop/SwitchDesktop；
- 去掉 SendInput 级（隐藏桌面恒失败，且按红线禁止）；
- 心跳窗改为每桌面一个可杀死的子进程（这样 `CloseDesktop` 才能稳定成功）；
- 帧服务默认绑 `127.0.0.1`（原版 0.0.0.0，无鉴权）；
- 任务栏按钮表可配置，默认值与原版一致；
- 新增单实例锁与 `/vdesk/version` 构建握手（原版没有；用于避免面板连到旧二进制），
  面板据此在 8790–8799 中选择**构建最新**的实例。

## License

MIT（与原版一致）。