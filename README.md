# hyprflow — Milestone 1 快速上手指南

## 1. 环境准备（Arch Linux）

```bash
sudo pacman -S go
```

## 2. 编译与测试

```bash
unzip hyprflow-m1.zip
cd hyprflow
go mod tidy
make test          # 运行 DAG 回环熔断、Fencing Token、跨 Workflow 互斥锁与 RingBuffer 单元测试
make build         # 编译静态 flow-shim (amd64/arm64) 并内嵌编译 bin/flow
make install       # 安装到 ~/.local/bin/flow
```

> 可选：复制适配器配置模板 `mkdir -p ~/.config/flow && cp examples/adapters.toml ~/.config/flow/adapters.toml`。

## 3. 五步验收闭环（Milestone 1）

### ① 启动后台守护进程 `flowd`
```bash
flow daemon
```

### ② 模板加载并运行一条带「隔离上下文 + 互斥锁 + 回环熔断 + Gate」的流水线
```bash
# 加载示例模板（使用内置零成本 mock 适配器）
WF_ID=$(flow wf load examples/templates/code-test.yaml | jq -r .id)
flow wf state "$WF_ID"

# 找到第一个节点并派发（会自动推进到第 2 节点并停在第 3 个人工 Gate）
FIRST_TK=$(flow wf state "$WF_ID" | jq -r '.tasks[0].id')
flow task dispatch "$FIRST_TK"

# 2 秒后查看状态：1、2 节点已完成，3 号节点停在 gate_pending
flow wf state "$WF_ID"

# 放行 Gate
GATE_TK=$(flow wf state "$WF_ID" | jq -r '.tasks[2].id')
flow task gate --decision approve "$GATE_TK"
```

### ③ 呼出 Master Agent 并体验零 `tmux` Raw PTY Attach
```bash
WF_ID=$(flow wf new "auth-refactor" | jq -r .id)

# 呼出 Master Agent（默认拉起 adapters.toml 里的 default_master，自动注入 flow mcp --role master）
# 若想先不消耗 API，可传 --adapter shell 测试原生 Kitty 手感
flow attach --master "$WF_ID" --adapter claude

# 随时关闭 Kitty 窗口或按 Ctrl+\ 即可 Detach，后台会话无损保活；再次执行 attach 立即回放历史并重绘 TUI
```

### ④ 动态改名（ID 与显示名解耦）
```bash
flow rename "$WF_ID" "auth-refactor-v2"
```

### ⑤ 单隧道跨机 SSH 接管（可在单机回环测试）
```bash
# 终端 1：建立单条 SSH Unix Socket 隧道
flow connect localhost --local-sock /tmp/flow-remote.sock

# 终端 2：通过这条隧道接管目标机器的全部 Workflow 与远端 SSH Agent
export FLOW_SOCK=/tmp/flow-remote.sock
flow wf list
flow attach --master "$WF_ID"
```
