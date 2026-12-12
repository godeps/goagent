# GoAgent：统一 Agent Adapter SDK

状态：分阶段实施。基准 GoIM c1f84ea1ad6fa154e1fa15030d812cadcce4180b、Saker 25761b70f0071345f5cc2b5532c9b690ab50ccf5。
目标：公共 Go SDK 管理外部 Agent 接入、能力协商、会话和原生事件，不重写 agent loop。
参考现有 GoIM interactive/runner 与 Saker Kernel，采用可选能力与显式宿主策略。

## 边界

- GoAgent 不依赖 GoIM/Saker/Hobby，不提供业务账户、IM 平台、持久化工作流、模型网关和远程服务。
- Agent SDK（codex-sdk-go、claude-agent-sdk-go、qoder-agent-sdk-go、codebuddy-agent-sdk-go）拥有协议及原生类型；优先复用，缺口先在原生 SDK 修复。
- interactive 持续双向会话：agent/session ID、Send、Events、权限/Goal/Steering 等可选接口。保留 CC-Connect 既有契约，不将独立执行器伪装成长连接。
- runner 按 turn 创建/恢复原生会话，宿主提供规范工作目录、环境过滤、进程树监督与审批。仅在收到明确原生终态且完成所需清理后确认成功。未知结果不得自动重放。
- driver 包提供原生 SDK 共享 transport/会话入口、事件消费、终态归一，并保留原生事件逃生口。Host Mode 由宿主注入 MCP/工具权限/沙箱策略；Native Mode 不改写 Agent 原生工具语义。未实现的能力不得声明。
- Saker 保留 AgentKernel、HostToolExecute、审计、模型/消息/工作流类型。仅迁移通用能力校验和通用驱动；不将宿主安全策略移入 SDK。
- GoIM 保留 IM Engine、各平台、消息 ID 到附件路径的安全映射、会话绑定、Goal 调度/通知、远程协议和设备鉴权。迁移 SDK 后维持现有 import path 的兼容别名。
- 远程执行使用宿主已有 GoIM remote / Mero；GoAgent 不另建远程鉴权或调度系统。
- GoAgent 原生接入 GoPI v1.0.0；GoPI 不依赖 GoAgent。宿主保留自己的授权与业务事务，复用 SDK 执行接口。

## 核心契约

能力模式 native、host_bridged、fallback、unsupported。缺失/未知模式不满足要求，fallback 需明确允许；声明针对 driver profile，不是品牌。
注册表显式注入，不隐式全局注册第三方驱动。允许独立的 turn executor 与 interactive session 驱动。
每个会话绑定宿主授权主体、workspace、agent/runtime profile 与 provider session ID；不可自动换线程。原生会话恢复和历史重放是不同能力。
事件保留原始来源与序列，EOF 不表示成功；取消请求与确认停止分开。失败/取消/超时/未知均不应被统计为成功。
审批 nonce 每次生成，绑定原请求与执行上下文；不因 provider item ID 复用而自动放行。SDK 不负责用户鉴权或决定是否放行。
能力不支持时拒绝；不把自定义工具桥接等同于对原生工具的全面强制控制。不得继承未授权 env、扩大 workspace、静默回退或下载 CLI。
独立持久化与多次执行：宿主负责 journal/outbox/fencing/idempotency。GoAgent 不自动重试可能已经产生外部副作用的 turn。

## 迁移阶段与验收门禁

| 阶段 | 交付 | 门禁 |
|---|---|---|
| P0 | 创建私有仓库、设计、依赖图、确定原生 SDK 版本 | 两仓基准和行为契约记录 |
| P1 | 抽取 GoIM runner、interactive 类型及 Saker 能力机制；Codex/Claude 共用 transport | GoAgent 单测、协议 fixture、race、vet；无宿主反向依赖 |
| P2 | GoIM runner 兼容别名，interactive 契约/注册表统一 | goim 相关测试；goim remote 协议、审批、进程回收和 Goal 无回归 |
| P3 | Saker 通用 capability、stream/terminal、Codex/Claude transport 接入 | Kernel 单测、host tool/MCP/permissions 回归；不改变 native loop |
| P4 | GoIM 全量 interactive 驱动解耦 IM Engine，逐 provider 移动；Saker 外部 Kernel 共享驱动 | 每个 agent 的原生行为/Goal/Steering/附件/恢复测试通过；消除重复 transport 与 event mapper |
| P5 | ACP/A2A、Pi、OpenCode、Qoder、CodeBuddy 等能力矩阵；GoPi、Hobby、Tally、Kao、SakerWork 接入 | 各宿主需求对照、真实 CLI、多平台及端到端测试 |
| P6 | v1.0 生产验收和版本发布 | 所有声明能力有真实证据；长任务/断线/并发/审批/预算/资源隔离；不把 mock 当真实 provider 测试 |

P1-P3 可独立发布和回滚；P4-P6 不应在缺失真实 CLI 验收时宣称完成。
每个迁移 PR 单独验证和合并；禁止在宿主仍不兼容时删除旧驱动。私有 Go module 使用宿主既有授权配置 GOPRIVATE/Git 凭证，不提交 token 或本地 replace。
重新公开需检查授权、上游许可、所有传递依赖可访问，重新执行干净构建。


## 2026-12-11：完整 GoIM 交互驱动迁移验收

- 15/15 GoIM 交互驱动集中到 GoAgent；Antigravity hook relay 一并迁移。
- GoIM 的旧 import path 仅保留 facade；宿主级原生 Goal、进度卡片、Pi /ps 以及 Gemini 多工作区隔离 fixture 留在宿主。
- Claude Code 的 IM 提示词改为显式 host_system_prompt，由 GoIM 注入；独立 SDK 默认不注入宿主提示词。
- 原 provider-specific opt-in 测试改为显式 JSON fixture，不直接读取 GoIM 私有配置。
- 本地 GoAgent 全量 go test、race、vet 通过；真实 Codex 0.175.0 对本地 Responses 请求捕获服务的新建/恢复与 effort 验证通过，系统自带 0.146.0 未达到本地服务请求验收。
- 仍需完成 Saker 剩余外部内核 transport 统一、其它宿主接入、多商业模型真实端到端与多平台验收。迁移不等于 v1.0 生产认证。

## 共享子进程协议 transport

- `transport/stdio` 管理显式 CLI、环境变量、stdio 和子进程回收；默认不继承环境，宿主可注入 trace context；宿主负责沙箱及进程树策略。
- `transport/acp` 使用原生 ACP SDK 握手，不替宿主处理授权、权限审批、MCP 或日志脱敏。
- `transport/jsonl` 提供有界 JSON 对象帧、完整换行、取消与关闭；不将 EOF 解释为成功。
- Saker 的 DSH/OpenCode ACP 和 Pi JSONL transport 可共享以上组件；其 native kernel 事件投影、Pi 会话锁、工具审批与 trace 保留在 Saker。
- 新 transport 是独立实现，未将 Saker SKL-1.0 源码重新许可到 GoAgent。

## 2026-12-12：真实 Agent 与 A2A 阶段

新增 CodeBuddy 原生 SDK 交互驱动（默认权限策略）、Qoder 严格终态与生命周期修复，以及官方 A2A SDK 的授权客户端接入和任务状态契约。GoIM 适配层和 Saker A2A 结果映射分别迁移；保留宿主鉴权、权限与持久化边界。真实模型验收通过公共注册表执行，使用 vipas 实际 HOME 与 PATH；当前通过 Codex、Claude Code、CodeBuddy 的新建/恢复文本对话，其他实测阻塞详见 [release-readiness.md](release-readiness.md)。P5/P6 尚未完成，禁止提前发布 v1.0。

## GoPI 原生接入

GoAgent v1.2.0 提供第 16 个驱动 gopi；原有 pi RPC 驱动保留。共享执行与检查点类型由 driver/gopi 提供，交互会话复用 GoPI 原生会话、任务与回执存储。Hobby 使用共享执行入口并保留与业务事务关联的检查点实现。详见 [GoPI 接入与迁移](native-gopi.md)。

## v1.3 模块职责

以 [AGENTS.md](../AGENTS.md) 为仓库工程约定。GoPI 提供原生执行与持久化任务；GoAgent 负责多 Agent 统一接口、媒体输入准备和有界自主目标。Hobby 继续保留业务事务中的授权和检查点所有权，并使用 GoAgent 公共入口。GoAgent 的原生会话支持按模型配置发送图片、显式文件解析及基于既有 GoPI 会话记录的目标恢复，不重复维护任务数据库。
