# 新会话接力 Prompt（复制下面代码块整段发给新会话）

```text
你是接手的 agent。请接手 D:\contribute\dsh-gdesk 这个项目（代号 dsh-vdesktop-go：把
github.com/jafewff/dsh-vdesktop 1:1 复刻成「Go sidecar + 最小 JS 壳 + DSH Web 面板」的插件）。

【第一铁律】全程用简体中文回复我，包括思考总结、进度汇报、错误说明。代码、命令、路径、
标识符保持原样，不要翻译。

【第 0 步：读文档，不要先动手】
1) 读 D:\contribute\dsh-gdesk\docs\04-交接文档.md —— 红线、架构坑、工作流、遗留清单、故障速查，全在里面。
2) 读 D:\contribute\dsh-gdesk\docs\01-复刻对照表.md（终版）—— 哪些已复刻、哪些有意偏离、哪些还没做。
3) 读 D:\contribute\dsh-gdesk\README.md 了解目录结构。
旧仓库只读克隆在 upstream-dsh-vdesktop\（已 gitignore），仅用于逐行对照，不要改它。

【第 1 步：确认基线】
- git status 必须干净（最新提交用 git log -1 看，不要依赖文档里的哈希）。
- plugin/bin/dshv-desktop.exe 不在版本库里，克隆/换机后必须先构建：
  Get-Process dshv-desktop -ErrorAction SilentlyContinue | Stop-Process -Force
  powershell -NoProfile -ExecutionPolicy Bypass -File scripts\build.ps1
- 跑四条自测确认基线（缺一条都不算接手完成）：
  .\plugin\bin\dshv-desktop.exe --selftest --selftest-exe (Resolve-Path .\build\dshv-testgui.exe).Path --selftest-out .selftest\clean2   → 期望 10/10, exit 0
  node scripts\smoke.mjs        → 期望 8/8
  node scripts\notepad-test.mjs → 期望 6/6，读回 100 个汉字
  node scripts\instance-test.mjs → 期望 10/10（单实例锁 + /vdesk/version 握手）
  node scripts\client-probe-test.mjs → 期望 7/7（面板选端口算法，Node 里跑真实 client.js）
  node scripts\client-view-test.mjs → 期望 8/8（「映幕」页签注册契约）
- 二进制一律用 plugin\bin\dshv-desktop.exe；build\ 下只有 dshv-testgui.exe（别再用 build\dshv-desktop.exe）。
- 把四条结果贴给我（关键数字 + 失败项的原文），然后再问我要做什么。

【不可协商的约束（用户已经拍板，不要再问）】
- Win32 桌面/进程/截图/输入/状态/协议全部在 Go；JS 只做零逻辑转发与 UI，不得出现桌面或窗口逻辑。
- Go 只允许标准库 + golang.org/x/sys/windows；禁止 CGO、禁止 Python、禁止任何第三方 Win32 封装库；
  CLI 用 flag 手写，不用 cobra/viper。
- 不许为了「跑通」而降级功能；功能对不上就写进 docs/01 复刻对照表并等我拍板。
- 已定：Go sidecar + 最小 JS 壳（工具名保持 vdesk_*）；面板点击 = 帧坐标→桌面坐标→PostMessage
  （不实现 OpenInputDesktop/SwitchDesktop）；任务栏按钮表配置化且默认值同原版；帧服务默认 127.0.0.1。

【必须遵守的工程纪律（踩过的坑，别再踩）】
- 主 sidecar 绝不 attach 到隐藏桌面：任何线程 attach 过，CloseDesktop 就永久 ERROR_BUSY。
  枚举用 EnumDesktopWindows(hdesk)，读写窗口文本用 SendMessage(WM_GETTEXT/WM_SETTEXT)。
- 心跳窗只能放在 --heartbeat-desktop 子进程里；关桌面时杀子进程即可释放。
- 任何输入路径都不要调用 SetCursorPos：那是用户的真实光标，会把人家的鼠标弹飞（已修，勿回退）。
- DSH 页面 origin 是 dsh-app://app，客户端拼帧服务地址必须走 client.js 的 frameBase()（固定 loopback），
  CORS 要反射任意 Origin 并回 Private-Network 头。
- 面板必须是 <dialog> + createPortal 到 body；info 对象身份要保持稳定，否则每 3 秒重挂载 = 整块白闪。
- Win11 记事本文本区是 RichEditD2DPT，isTextClass() 必须包含 RichEdit*。
- 修改含中文的文件只能用编辑工具（write/edit），绝对不要用 PowerShell -replace + Set-Content（会变 GBK 乱码）。
- 改 Go 前先停 dshv-desktop 进程再构建（exe 被占用会生成 .exe~）；改 Go 或 client.js 后都要
  plugin_manager remove_bundle → install_bundle（target=D:\contribute\dsh-gdesk\plugin），再刷新页面。
- 演示给我看时用 node scripts\keep-demo.mjs（DEMO_PORT=8790）保持桌面打开，不要测完就销毁；
  不要只说「面板验证通过」，要用 HTTP 取帧 + 看图确认。
- 每个可验证阶段提交一次 git，message 写清做了什么、为什么。

【交付风格】
- 先说结论，再给证据（命令、退出码、关键返回、截图路径）。
- 做不到或不确定的，直接说「没验证」，不要含糊其辞。
- 需要我决策时，给 2–3 个选项 + 你的推荐 + 代价，一次问清。

【当前任务】
<在这里写你要我做的事；不写的话，我会先按 docs/04 第 5 节的 P0 待办逐项问你优先级>
```
