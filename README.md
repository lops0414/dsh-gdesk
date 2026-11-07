# dsh-gdesk

`dsh-vdesktop` 的 Go 重写版（代号 **dsh-vdesktop-go**）：1:1 功能对等的 DSH 插件。

- 所有 Win32 桌面操作、进程管理、截图/编码、输入模拟、状态管理、帧数据面协议全部在 Go 里实现；
- TS/JS 只做 cordis 宿主侧零逻辑胶水（注册 12 个 `vdesk_*` 工具 → 转发 Go sidecar；注册 Web 面板）；
- 只依赖 Go 标准库 + `golang.org/x/sys/windows`，不使用 CGO、不引入第三方 Win32 封装。

## 当前阶段

**Phase 0（调研）已完成，等待确认《复刻对照表》后进入实现。**

- [原版功能清单](docs/00-原版功能清单.md)
- [复刻对照表](docs/01-复刻对照表.md) ← 待确认
- [DSH 插件 API 调研](docs/02-DSH插件API调研.md)

`upstream-dsh-vdesktop/` 是原仓库的只读克隆（`jafewff/dsh-vdesktop@5ea4840`，v0.2.0），
已被 `.gitignore` 排除，仅用于逐行对照。