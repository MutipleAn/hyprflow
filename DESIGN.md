# hyprflow — 完整架构与产品设计定稿 (v0.1)

## 1. 产品定位与核心原则

`hyprflow` 是运行在 **Hyprland 平铺窗口管理器** 与 **Kitty 原生终端** 上的通用多 Agent 任务流编排操作系统。

核心设计哲学：**“窗口即节点，边框即状态，终端即执行体，内核只定原语、不锁流程。”**

1. **进程与窗口彻底解耦**：所有 Agent（含 Master Agent）均在后台无头运行；桌面默认仅显示 1 个主控雷达窗口，按需点选或按 `Enter` / `c` 弹出原生 Kitty 窗口，关闭窗口仅触发 Detach，后台进程零中断。
2. **原生 Hyprland 自由度**：主控（Wayland `xdg-toplevel`）与全部弹出的 Kitty 窗口均为平级 Hyprland 窗口，完全遵守用户平铺布局、拖拽互换、Workspace 分流与 `windowrule` 规则；不自带系统级顶栏。
3. **零 `tmux` 原生 Kitty 手感**：内置 **Raw PTY 透传层**（`flowd` + 远端静态 `flow-shim`），热路径零解析直通原始字节流，保留原生 Kitty GPU 平滑滚屏、拖拽选字与现代键盘协议（`Shift+Enter` / `DEC 2026` / `OSC 52`）。
4. **单隧道跨设备 SSH 接管**：所有组件（主控 UI、Kitty Attach、Master MCP）统一连接锚点宿主设备 A 的 `control.sock`。设备 B 仅需一条 `ssh -L` 隧道即可接管设备 A 上的全部 Workflow，并透明穿透设备 A 连向内网机器 C 的 SSH Agent。
5. **不可变 ID 与可变显示名解耦**：目录、PTY 会话、Socket、Artifact 均绑定不可变短 ID（`wf_*` / `tk_*`），Workflow 与 Task 显示名随时可就地修改并热更新 Kitty 窗口标题。

---

## 2. 界面与交互定稿（方案 B：极简 DAG 雷达 + 按需 Master Agent）

- **无左侧多 Workflow 侧边栏**：释放横向空间；通过主控内嵌顶栏的 `▾ ✎ <wf_name> [x/y] Ctrl+K` 弹出命令面板模糊切换 Workflow，或在不同 Hyprland Workspace 各自打开独立主控。
- **无内嵌聊天框**：不重复造低配聊天 UI。Master Agent 是绑定在当前 Workflow 上的特权节点，**默认隐藏**；按 `c` 或点击顶栏 `★ Master (c)` 弹出金色边框的原生 Kitty，直接复用用户现有 CLI Agent（Claude / Qoder / agy 等）的全部能力与订阅额度。
- **双入口统一启动**：
  - CLI：`flow ui [--ssh <host>] [--wf <wf_id>]`
  - Quickshell (`Win + Tab`)：`FloatingWindow` (`xdg-toplevel`) + `IpcHandler`，在当前 Workspace 与 `special:flow` 之间秒切。
- **Hyprland 边框语义**：青色（Local 运行）、紫色（SSH 远端运行）、金色（Master Agent）、绿色（DONE）、琥珀色（GATE / 等待人工确认）、红色（FAILED / BLOCKED）。

---

## 3. 内核 5 个业务无关的通用编排原语

软件内核绝不写死任何具体研发流程，仅提供 5 个通用底座原语，支持“空白起手由 Master 动态拼装”、“YAML 模板启动”、“运行时热改图”三种用法：

1. **条件边与回环熔断**：按节点上报的 `verdict`（`pass` / `reject`）走不同边；所有构成环路的回边必须声明 `max_loops > 0`，超限自动升级为 `gate_pending` 防死循环。
2. **上下文边界策略**：节点级声明 `fresh`（强隔离全新会话，仅注入显式 Artifact 路径）或 `resume`（续接会话）。
3. **扇出 / 扇入汇聚**：支持并行分支派发，下游节点自动等待所有入边上游节点 `done` 后汇聚触发。
4. **跨 Workflow 资源互斥锁（Mutex）**：节点声明 `locks: ["board-01"]`，跨 Workflow 原子抢锁；锁被占用时进入 `queued_lock`，持有者结束释放后自动唤醒等待队列。
5. **人工门控（Gate）**：挂起下游流转并高亮琥珀色，支持放行（`approve`）或携带反馈打回上游指定节点（`reject` + `loop_to`）。

---

## 4. 总体技术架构

```text
【桌面交互层 (本机或设备 B)】
  flow-ui (Quickshell FloatingWindow) ──NDJSON──▶ flow bridge --stdio ──┐
  Kitty Windows (Master / Worker)     ──RawPTY──▶ flow attach         ──┼──▶ control.sock (本地或 SSH -L)
                                                                        ▼
【核心守护层 (设备 A: flow daemon)】
  ├─ IPC Server (control.sock: RPC / ATTACH / SUBSCRIBE + callback.sock)
  ├─ DAG Engine (5 原语 + 3 级完工判定 + Fencing Token + 决策备忘录)
  ├─ SQLite WAL (8 表: workflows/tasks/task_edges/task_runs/artifacts/resource_locks/decisions/events)
  ├─ Adapter Engine (~/.config/flow/adapters.toml + prompt.md + scoped mcp_config.json)
  └─ Transport Manager
      ├─ Local: 内置 ptybroker (creack/pty + 2MB RingBuffer + Last-Focus Wins SIGWINCH)
      └─ SSH:   ControlMaster + 自动推送静态 flow-shim + -R 反向 Callback Sock / 原子文件兜底
```

---

## 5. Raw PTY 透传帧协议（零 `tmux`）

统一 5 字节帧头：`[1B Type][4B BigEndian Length][Payload]`

| Type | 方向 | 说明 |
| :--- | :--- | :--- |
| `0x01 STDIN` | Kitty → PTY | 原始按键直通（触发 `human_intervened=1` 挂起超时熔断） |
| `0x02 STDOUT` | PTY → Kitty | 零解析原始字节直通 + 旁路写入 2MB 环形缓冲 |
| `0x03 RESIZE` | Kitty → PTY | 4 字节 `(rows, cols)`，仅当前 `CONTROL` 客户端生效 |
| `0x04 REPLAY` | PTY → Kitty | Attach 时下发历史环形缓冲并触发 `SIGWINCH` 促使 TUI 重绘 |
| `0x05 ROLE` | PTY → Kitty | `CONTROL` / `READ_ONLY`（多端同时 Attach 时按回车抢回控制权） |
| `0x06 EXIT` | PTY → Kitty | 4 字节退出码 |

---

## 6. 3 级完工判定与防乱序协议

1. **Level 1（显式结构化上报，`flow.report/v1`）**：
   - 通道优先级：Worker MCP (`flow_report_result`) → CLI 回调 (`flow report` → `callback.sock` / SSH `-R`) → 原子结果文件 (`mv report.json.tmp report.json`)。
   - **Fencing Token**：每次运行分配唯一 `attempt_token`，迟到或重复上报被直接拒绝。
2. **Level 2（进程退出 + 产物断言）**：`oneshot` 进程退出码为 0 但未调 Level 1 时，校验声明的 `expected_artifacts` 非空则自动推进；缺失则转 `need_human`。
3. **Level 3（交互静默探测）**：保留 PTY 最后活跃时间戳与 `flow_tail_pty` 诊断能力，不误杀、不瞎猜完成。

---

## 7. Master Agent `/clear` 恢复与 MCP 工具集

- **持久化状态外置**：Workflow 拓扑、最新产物索引、用户口头长期约束全部持久化于 SQLite 与 `.flow/workflows/<wf_id>/decisions.md`。Master 执行 `/clear` 后调用 `flow_get_state` 即可秒级恢复完整约束且 Token 归零。
- **权限隔离**：
  - Master (`flow mcp --role master --wf <wf_id>`)：12 个调度工具（`flow_get_state`, `flow_read_artifact`, `flow_tail_pty`, `flow_record_decision`, `flow_upsert_task`, `flow_link_tasks`, `flow_delete_task`, `flow_rename`, `flow_dispatch_task`, `flow_control_task`, `flow_resolve_gate`, `flow_send_to_task`）。
  - Worker (`flow mcp --role worker --run <run_id> --token <tok>`)：仅 2 个上报工具（`flow_report_progress`, `flow_report_result`）。

---

## 8. 三阶段里程碑

- **Milestone 1（已交付）**：纯 Go 后端 `flow` + 零依赖 `flow-shim`（SQLite WAL、5 原语 DAG 引擎、Raw PTY 透传、SSH 自动部署与单隧道接管、声明式 Adapter、3 级上报、Master/Worker MCP Server、全套 CLI 与单元测试）。
- **Milestone 2（已交付）**：Hyprland 原生 `.socket.sock`/`.socket2.sock` 联动（按需弹出/防重复聚焦/Catppuccin 状态边框着色/Gate 跳转/`Win+Tab` 切换）+ Kitty `--listen-on` 改名热更新标题 + `flow connect --desktop` 单隧道跨机接管（含 RTT 测速与自动重连）+ `flow bridge --stdio --desktop` 预留 M3 Quickshell 桥接。
- **Milestone 3（已交付，v0.1 MVP 完结）**：Quickshell QML `FloatingWindow` (`xdg-toplevel`) 极简 DAG 雷达主控（内嵌顶栏、自动分层 DAG 与 `on_reject` 回环弧线、按需 Master Agent 呼出、就地改名、Event Bus、`Ctrl+K`/`Ctrl+H` 模糊切换器、Gate 审批弹窗、`StatusPill.qml` 可选顶栏胶囊、以及 `flow ui [--ssh|--wf|--toggle]` CLI 与 `Win+Tab` 统一入口）。
- **Milestone 4（v0.2 实战加固，建议日常使用 1~2 周后按痛点推进）**：Git Worktree 自动生命周期管理（并行分支物理隔离与清理）、`flowd` 重启后接管既有远端 `flow-shim`、Level 3 交互式 PTY 静默/确认弹窗自动探测、`systemd --user` 单元化。
- **Milestone 5（v0.3 可选增强）**：画布交互式建节点/拖拽连线、模板库管理与 Token/耗时可观测面板。
