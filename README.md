# mygpt-cf-tunnel-runtime

面向 GPT / Coding Agent 的精简远程执行 Runtime。

> **复杂性留在 Runtime，简单性留给 Agent。**
>
> Runtime observes facts; Agent decides intent.

## 为什么重新做一个 Runtime

`mygpt-cf-tunnel-runtime` 不从旧项目 fork，而是从空仓库重新设计。目标不是继续增加更多 Action，而是重新划清 Agent 与执行系统之间的责任边界：

- **Agent 管意图**：执行什么、结果是否足够、失败后下一步做什么。
- **Runtime 管进程**：启动、等待、前后台转换、stdout/stderr、退出状态、超时、回收。
- **长期服务交给真正的 supervisor**：systemd、Docker、Kubernetes 等。

确定性的机制不应该消耗模型推理。

## Agent 只看到两个动作

### `execute`

执行一条非交互式 Bash 命令。

Runtime 会先正常执行并等待一个很短的前台窗口：

- 命令很快结束：直接返回 `completed` / `failed` 和结果。
- 命令仍在运行：Runtime 自动持有该进程，返回 `running` 和 `task_id`。

Agent **不需要预测**一条命令是短任务还是长任务。

### `observe`

只在 `execute` 返回 `running` 时使用。

Agent 只提供 `task_id`。等待时间、状态变化检测等都由 Runtime 内部处理，不向模型暴露 `revision`、`wait_seconds`、PID 等机制参数。

## 当前架构

```text
GPT / Agent
    │
    │ execute / observe
    ▼
API
    │
    ▼
Task Runtime
    │
    ├── process group
    ├── bounded output
    ├── execution limit
    ├── state tracking
    ├── cancellation
    └── cleanup
    │
    ▼
Linux process
```

当前版本刻意保持单机、内存态和少依赖。没有数据库、消息队列、插件系统、WebSocket 或多层抽象。

## 状态模型

对 Agent 只暴露三个状态：

- `running`
- `completed`
- `failed`

内部实现可以增长，但 Agent-facing API 应保持收敛。

## 默认运行策略

- 前台等待：8 秒
- `observe` 最长等待任务结束：10 秒；若仍在运行则返回最新快照
- 单任务执行上限：30 分钟
- 完成任务缓存窗口：15 分钟；达到容量时可提前淘汰已完成任务
- 最大任务数：128
- 每个任务最多保留最近 64 KiB 输出

这些是 Runtime policy，不是模型参数。可通过环境变量调整，但这些参数不会出现在 GPT Action schema 中。

| 环境变量 | 默认值 |
| --- | --- |
| `MYGPT_ADDR` | `127.0.0.1:8787` |
| `MYGPT_FOREGROUND_WAIT` | `8s` |
| `MYGPT_OBSERVE_WAIT` | `10s` |
| `MYGPT_EXECUTION_LIMIT` | `30m` |
| `MYGPT_TERMINATE_GRACE` | `2s` |
| `MYGPT_COMPLETED_TTL` | `15m` |
| `MYGPT_MAX_TASKS` | `128` |
| `MYGPT_MAX_OUTPUT_BYTES` | `65536` |

`MYGPT_TOKEN` 没有默认值且必须提供。所有数值 policy 都在 Runtime 启动时校验；非法配置直接拒绝启动。

## 运行

要求 Go 1.24+。

```bash
go build -trimpath -o bin/mygpt-cf-tunnel-runtime ./cmd/server
MYGPT_TOKEN='replace-with-a-long-random-secret' ./bin/mygpt-cf-tunnel-runtime
```

默认监听：

```text
127.0.0.1:8787
```

命令继承 Runtime 服务进程的 Linux 身份与环境；Runtime 本身不会隐式提权。需要 root 权限时，应明确由 systemd / 容器等部署层决定服务身份。

适合由 Cloudflare Tunnel 或本机反向代理暴露 HTTPS，而不是直接监听公网地址。

健康检查：

```bash
curl http://127.0.0.1:8787/health
```

OpenAPI：

```text
http://127.0.0.1:8787/openapi.json
```


## Host 控制面

Runtime 提供一个给人或运维系统使用的取消入口：

```http
DELETE /v1/tasks/{task_id}
Authorization: Bearer <MYGPT_TOKEN>
```

它**不会出现在 `/openapi.json`**，因此不会成为 GPT 的第三个 Action。这里刻意区分两层 API：

- Agent surface：`execute`、`observe`
- Host control surface：取消任务、服务启停等确定性控制

取消最终由 Runtime 对整个进程组执行，Agent 不参与 signal、grace period 或进程回收。

## systemd 部署

仓库提供一个最小 systemd unit 和环境文件模板，不额外引入安装器或部署框架：

```bash
go build -trimpath -o ./bin/mygpt-cf-tunnel-runtime ./cmd/server
sudo install -m 755 ./bin/mygpt-cf-tunnel-runtime /usr/local/bin/mygpt-cf-tunnel-runtime
sudo install -m 600 deploy/mygpt-cf-tunnel-runtime.env.example /etc/mygpt-cf-tunnel-runtime.env
sudo install -m 644 deploy/mygpt-cf-tunnel-runtime.service /etc/systemd/system/mygpt-cf-tunnel-runtime.service
sudoedit /etc/mygpt-cf-tunnel-runtime.env
sudo systemctl daemon-reload
sudo systemctl enable --now mygpt-cf-tunnel-runtime
```

默认 system service 没有设置 `User=`，因此由 systemd 的默认身份（root）运行；如果不需要 root shell，应在 unit override 中显式设置受限用户。

停止服务时，Runtime 会先终止自己持有的任务进程组；systemd 的 `KillMode=mixed` 作为最后的进程清理保障。长期服务本身仍应交给 systemd / Docker 等 supervisor 管理，而不是作为 Runtime Task 长期驻留。

### Cloudflare Tunnel

Runtime 默认只绑定 loopback。Cloudflare Tunnel 只需要把公网 hostname 转发到：

```text
http://127.0.0.1:8787
```

Bearer Token 仍然是 Runtime 自身的认证边界；Tunnel 不替代 API 认证。

## 安全边界

这个服务能够执行任意 shell 命令，因此默认设计假设它运行在你完全控制的 VPS 上，并通过 Bearer Token + Cloudflare Tunnel / 私有网络保护。

不要把无认证实例直接暴露到公网。

## 设计原则

1. **Runtime 管 process，Agent 管 intent。**
2. **能观察的事实，不让模型预测。**
3. **确定性机制，不消耗模型推理。**
4. **内部可以复杂，对 Agent 的接口必须简单。**
5. **Concrete first。只有出现第二个真实实现时才抽象接口。**
6. **长期服务不归 Task Runtime 管。**
7. **默认有界：任务数、输出、执行时间和保留时间都有上限。**
8. **取消属于 Runtime lifecycle，不因此增加 Agent tool。**

## 当前阶段

这是新的独立实现，当前首先验证最核心的执行模型。后续扩展应以不破坏 Agent-facing simplicity 为前提。
