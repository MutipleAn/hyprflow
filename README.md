# hyprflow — Milestone 3（v0.1 MVP 完整交付）

包含完整的 **Go 单二进制后端（M1 + M2）** 与 **Quickshell QML DAG 雷达主控界面（M3）**。

## 1. 环境准备与安装（Arch Linux）

```bash
# 确保已安装 go, kitty, quickshell
sudo pacman -S go kitty
# 若未装 quickshell：paru -S quickshell 或 yay -S quickshell

unzip hyprflow-m3.zip
cd hyprflow
go mod tidy
make test          # 运行 M1 + M2 + M3 (含 org.quickshell 窗口识别) 全部 Go 单元测试
make install-all   # 编译安装 ~/.local/bin/flow + ~/.local/bin/flow-shim + ~/.config/quickshell/hyprflow/
```

## 2. Hyprland 与适配器配置

```bash
mkdir -p ~/.config/flow ~/.config/hypr
cp examples/adapters.toml ~/.config/flow/adapters.toml
cp examples/hyprland.conf ~/.config/hypr/hyprflow.conf
# 在 ~/.config/hypr/hyprland.conf 中加入:
# source = ~/.config/hypr/hyprflow.conf
```

## 3. 启动与日常使用

### ① 启动核心守护进程
```bash
flow daemon
```

### ② 两种统一方式打开主控雷达（完全遵守 Hyprland 平铺与拖拽规则）
- **快捷键**：直接按 **`Win + Tab`**（`flow ui --toggle`），未运行则自动拉起 Quickshell 主控窗口，已运行则在当前 Workspace 与 `special:flow` 抽屉之间秒切。
- **CLI 启动**：
  ```bash
  flow ui                                       # 打开本机主控雷达
  flow ui --wf <wf_id>                          # 直接定位到指定 Workflow
  flow ui --ssh workstation-a                   # 接管已建立隧道的远程宿主 workstation-a
  ```

### ③ 主控雷达纯键盘流（Vim 肌肉记忆）

| 快捷键 | 功能 |
| :--- | :--- |
| `j` / `k` / `h` / `l` 或方向键 | 在 DAG 节点间移动选中焦点 |
| `Enter` / 双击节点卡片 | 按需弹出/聚焦该节点的原生 Kitty 终端（零 `tmux`）；若为待审批 Gate 则直接放行 |
| `c` 或点击顶栏 `★ Master (c)` | 按需呼出/聚焦金色边框的 **Master Agent (MCP)** Kitty 终端 |
| `a` / `x` | 对当前选中的 `GATE` 节点快速 Approve 或弹窗填写反馈 Reject |
| `d` | 立即派发（Run）当前选中的 `PENDING` / `FAILED` Worker 节点 |
| `r` / `F2` / `Shift + R` | 就地改名当前 Task（`r`/`F2`）或当前 Workflow（`Shift+R`），实时热更新 Kitty 窗口标题 |
| `Ctrl + K` | 模糊搜索切换 Workflow，或直接输入新名称创建空白 Workflow |
| `Ctrl + H` | 切换宿主（`LOCAL` 与所有活跃 SSH 接管隧道，显示实时 RTT） |
| `g` | 一键跳转聚焦等待人工审批的 Gate |

### ④ 跨设备单隧道 SSH 接管（在设备 B 操作设备 A 全部 Workflow）
```bash
# 终端 1：建立一条 SSH Unix Socket 隧道（带自动重连与 RTT 探测）
flow connect workstation-a

# 终端 2：直接拉起连向 workstation-a 的主控雷达（或在已开主控里按 Ctrl+H 切换）
flow ui --ssh workstation-a
```

### ⑤ 可选：在你现有的 Quickshell 顶栏里挂载状态小胶囊
在你的顶栏 QML 中导入 `~/.config/quickshell/hyprflow/StatusPill.qml`：
```qml
StatusPill {
    flowBin: "flow"
}
```
平时只显示 `3⚡`，遇到审批或报错自动变琥珀色 `1 GATE` / 红色 `1 ERR`，点击即切换主控雷达。
