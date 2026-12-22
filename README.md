# hyprflow — Milestone 2 交付说明与快速上手

已包含 `hyprflow-m1-fixes.patch` 全部修复，并新增 **Milestone 2（Hyprland IPC + Kitty 远程控制 + 单隧道跨机接管）** 完整实现。

## 1. 编译与测试（Arch Linux）

```bash
unzip hyprflow-m2.zip
cd hyprflow
go mod tidy
make test          # 运行 M1 (DAG回环熔断/围栏令牌/跨WF互斥锁/RingBuffer) + M2 (Hyprland IPC/防重复弹出/热改名/Win+Tab) 全部单元测试
make build         # 编译静态 flow-shim (amd64/arm64) 并内嵌编译 bin/flow
make install       # 安装到 ~/.local/bin/flow
```

## 2. Hyprland 配置接入

将 `examples/hyprland.conf` 复制到 `~/.config/hypr/hyprflow.conf`，并在 `hyprland.conf` 中引入：

```ini
source = ~/.config/hypr/hyprflow.conf
```

## 3. Milestone 2 核心功能验收清单

### ① 启动守护进程 + 桌面联动器
```bash
# 终端 1：启动核心编排守护进程
flow daemon

# 终端 2：启动本地 Hyprland + Kitty 桌面联动器（监听状态变更自动改边框色、改名热更新 Kitty 标题、Gate 桌面通知）
flow desktop --notify=true
```

### ② 按需弹出 Kitty 与防重复聚焦
```bash
WF_ID=$(flow wf load examples/templates/code-test.yaml | jq -r .id)
FIRST_TK=$(flow wf state "$WF_ID" | jq -r '.tasks[0].id')

# 呼出 Master Agent（金色边框，自动挂载 flow mcp --role master）
flow open --master "$WF_ID" --adapter shell

# 再次执行同一命令：不会重复开新窗口，直接通过 Hyprland focuswindow 跳过去聚焦（哪怕你已把它拖到别的 Workspace）
flow open --master "$WF_ID"

# 关闭 Kitty 窗口（Super+Q）：仅 Detach，后台 Raw PTY 会话继续保活
```

### ③ 动态改名热更新 Kitty 窗口标题（零中断）
```bash
# 在 Master 或 Worker 的 Kitty 打开状态下直接改名，观察 Kitty Wayland 标题实时变化
flow rename "$WF_ID" "auth-refactor-v2"
```

### ④ 视图管理、Gate 一键跳转与 `Win + Tab` 切换
```bash
flow views list          # 查看当前所有已打开的 Kitty 视图与 Hyprland 窗口地址
flow jump-gate           # Super+Shift+A：一键聚焦等待人工审批的节点
flow views close         # Super+Shift+X：一键 Detach 关闭所有弹出的 Agent Kitty
flow toggle-ui           # Win+Tab：在当前 Workspace 与 special:flow 间切换主控窗口
```

### ⑤ 单隧道跨机 SSH 接管（同时带本地 Hyprland 桌面联动）
```bash
# 在设备 B 上一键接管设备 A（自动测 RTT 延迟、断线重连，并在设备 B 本地直接联动 Hyprland/Kitty）
flow connect workstation-a --desktop

# 另开终端查看连接状态与 RTT：
flow connect --list
export FLOW_SOCK=~/.cache/flow/workstation-a.sock
flow wf list
flow open --master <workstation-a 上的 wf_id>
```
