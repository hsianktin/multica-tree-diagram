<!-- Images use a CDN pinned to a commit because raw.githubusercontent.com sometimes returns 503. When an image changes, push it first and then update the commit in these URLs. -->
<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/logo-dark.svg">
  <img src="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/logo-light.svg" width="64" alt="Multica 标识">
</picture>

# Multica - Tree Diagram ver.

### 面向 Super Agent 时代的工作区

**在同一个项目中统一协调 Agent 与计算，从目标出发，经执行、证据和评审持续推进。**

Tree Diagram 是基于 [Multica](https://github.com/multica-ai/multica) 的独立定制分支（flavored fork），面向长期工程、研究及运营任务，提供项目共享上下文、分层 Agent 协作、受监督计算和人工验收。

[**快速开始**](GETTING_STARTED.md) &nbsp;·&nbsp; [探索工作区](#探索工作区) &nbsp;·&nbsp; [版本说明](RELEASE.md) &nbsp;·&nbsp; [English](README.md)

<sub>自部署 · 使用自己的 Agent 和算力 · 源码可用</sub>

</div>

![Multica Super Agent 系统图，展示持久项目上下文、两种协作拓扑、监督计算及证据回流](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/super-agent-system.svg)

## 我们的核心观点：项目是持续协作的基本单位

Agent 的协作价值来自对上下文、证据和决策的持续积累。我们把**项目**作为持久的协调单位，把每次 Agent 运行作为其中的一次执行。即使 Agent 暂停、恢复或发生任务交接，项目目标、协作结构和进度仍然可以追踪。

Super Agent 需要四项关键能力。

- **持久上下文**，共享目标、方法、资源及验收标准。
- **显式协作**，Manager 通过可追踪的请求与评审协调任务，树结构使任务的层级与依赖可视化。
- **Agent + Compute 统一协调**，把 Agent 执行与受监督计算同时作为一等任务，统一呈现队列、资源状态、进度及终态事件。Agent 可以在长时间计算期间结束当前轮次，待结果到达后继续工作。
- **证据驱动的验收**，保留产物、决策及其来源，让人和 Agent 都能审查结果再推进。

一个需要数天才能完成的复杂项目，可以由 Project Manager 制定计划，由不同 Agent 实现方案、独立验证和评审结果。计算作业在你连接的服务器上执行，Manager 根据结果协调后续工作。你可以随时进入对应对话、查看产物或参与决策。

Tree Diagram 在上游 Multica 的 Issue 和 Agent 基础上，进一步支持 **树结构的 Super Agent**。Project Manager 拥有持续的协调对话和记忆，研究分支各自保留问题、上下文、依赖、运行记录与结论，整个项目的状态可以跨越单次 Agent 运行持续存在。

| Development 模式 | Research 模式 |
| --- | --- |
| **以 Manager 为中心。** 拆分有依赖的 Issue，派发实现和验收工作，追踪不同对话间的交接。 | **以研究树为中心。** 将开放问题分解为多个分支，按依赖推进，审查各分支结果。 |

两种模式共享项目上下文、Agent 对话和执行记录，可根据实际工作的性质选择。

### 可视化 Agent 之间的协作

每个项目都有独立的 **Coordination** 顶层页面。Topology 展示不同对话之间的交互关系与停滞位置，Timeline 展示请求、决策和运行在时间上的联系。

#### Development · Manager 中心拓扑

![以项目 Manager 为中心的 Issue 协作拓扑](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/development-coordination.png)

追踪 Manager 的派发、Issue 之间的交接与审核。

#### Research · 研究树交互拓扑

![研究节点树上叠加的 Agent 交互路径](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/research-coordination.png)

在研究树的节点上直接查看不同分支及上级之间的交互关系。

选择交互记录即可查看其来源与状态。既能过滤待处理的问题，也能展示完整的往来记录以理解项目协调过程。两张截图均为实际应用，使用规模相同的演示数据（六个对话、五条交互）。

## 为什么选择 Tree Diagram？

现有 Agent 协作平台已经提供了多样的编排能力。Tree Diagram 将这些能力放进持续的项目中，重点整合协作、计算和证据评审。

| 代表性方案 | 主要关注点 | Tree Diagram 的具体扩展 |
| --- | --- | --- |
| [Claude Code Agent Teams](https://code.claude.com/docs/en/workflows) | Lead Agent 协调多个会话，以共享任务列表为中心。 | 跨 Provider 与 Runtime 的团队、持续项目结构、交互拓扑及多机计算。 |
| [CrewAI](https://docs.crewai.com/v1.14.6/en/concepts/crews) | Agent 角色、Crews 和可配置的任务执行策略。 | 直接使用现成 Agent CLI 的协作工作区，包含任务派发、资源状态、文件预览与可追踪交接。 |
| [LangGraph](https://docs.langchain.com/oss/python/langgraph/overview) | 可编程工作流图、持久状态及人工干预。 | 直接可用的项目级 Issue 和研究树拓扑，实时 Agent + Compute 协调，以及可审查的证据和决策对话。 |
| 原版 [Multica](https://multica.ai/docs/how-multica-works) · [项目](https://multica.ai/docs/projects) | Agent、Issue 执行、工作流、Runtime 和项目目录等共享基础。 | 专属 Project Manager 及记忆、Research Tree、两类交互拓扑、具有资源准入与 ETA 的 Compute、持久资源事件等待、会话级动态预览和统一进展时间线。 |

### 本分支的核心优势

| 核心能力 | 具体实现与价值 |
| --- | --- |
| **具有验收与恢复机制的协作闭环** | Decision Packet 向上级 Manager 交付目标、验收标准、已有证据及缺口。记录通过、请求修改、重新分配和升级等决策；向 Agent 交接时验证后续 Run 是否实际派发。Manager 据此推进工作、处理悬空交接和阻塞。 |
| **Agent + Compute 资源感知调度** | 研究树维护 Active Front 和 AND 关键路径，可以结合任务优先级及等待时间影响 Agent 派发顺序。Compute 提供试运行画像、正式作业准入、主机环境指纹、远程放置和终态回调；事件订阅让等待资源的对话恢复执行。 |
| **覆盖整个项目的协作可视化** | 两种交互拓扑和时间线基于实际记录展示跨对话请求、决策与运行。系统区分有证据的状态、推断出的未回复和记录不完整的情况。工作区首页同时呈现 Agent、Compute 和资源等待进度。 |
| **可持续的对话上下文与证据评审** | Project Manager 的记忆按项目保存并版本化。Agent 获取当前项目相关上下文，按需读取 CLI 指引。会话级多文件 Pin、证据直达链接和跨对话共享让不同 Agent 与人工评审者能够沿着原始工作继续处理。 |

以上能力已在本版本实现。Research 模式还提供结构化命题、Consensus 和版本化报告，供需要进一步组织研究过程的团队使用。

操作细节见[研究与项目指南](server/internal/service/builtin_skills/multica-projects-and-resources/SKILL.md)及[决策通知指南](server/internal/service/builtin_skills/multica-working-on-issues/SKILL.md#decision-notices-answer-with-one-recorded-decision)。

### 统一调度 Agent 和 Compute 的实际例子

Manager 派发数据分析任务。Agent 先运行单核试验，再根据资源画像提交更大的 Compute 作业，随后结束当前对话轮次。计算调度器根据目标主机的 CPU 和内存进行准入。计算完成后，回调唤醒原提交 Agent，Manager 可以同时在工作区看到等待中的对话和运行中的计算。

若额度、运行时连接或计算资源不足，Agent 可以订阅相应事件，满足条件后恢复。Agent 派发与 Compute 准入各自执行资源约束，共享项目上下文及执行进展。这让长期、多阶段的工作在同一系统中可视化、可调度、可验收。

## 探索工作区

### 看见整个项目组合的进展

![工作区首页，按项目聚合 Agent 运行、计算任务与时间线](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/home.png)

首页自动刷新，汇聚活跃 Agent、Compute 作业、Issue 里程碑和研究节点的执行时间线。活跃项目优先展示，同时保留待关注事项与近期少有进展的项目。状态栏突出需要关注的运行和资源状态。

### 围绕持续目标组织团队

| **研究树与 Main Agent** | **Project Home 共享上下文** |
| :--- | :--- |
| [![研究树与项目 Manager 的对话](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/research-tree.png)](docs/assets/workspace-edition/research-tree.png) | [![Project Home 的共享简介与项目资源](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/project-context.png)](docs/assets/workspace-edition/project-context.png) |
| 围绕研究问题组织节点、依赖、证据与结论。 | 记录项目目标、方法、规则及关键资料，供不同 Agent 使用。 |

- **Project Manager** 拥有独立的 Main Agent 对话和版本化记忆，协调派发、评审和后续任务。
- **项目协调记录** 在 Coordination 页面查看跨对话请求、决策和运行回执，也可执行 `multica project coordination PROJECT_ID` 获取记录。
- **跨对话协作** 将 Issue、Main Agent、研究节点统一为独立对话，支持跨对话 @ 消息、Agent 与成员订阅，以及不同 Issue 的里程碑联动。
- **项目目录绑定** 让不同项目使用各自的代码、数据和文档目录。Direct 模式串行使用同一目录，Parallel 模式在支持的 Git 仓库中使用隔离 worktree。

### 让 Agent 使用真实计算资源

![独立 Compute 界面，展示主机资源、计算进度和预计耗时](https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/compute-estimates.png)

Compute 将长时间计算交给连接的主机监督，Agent 可以在作业运行期间结束自己的对话轮次。

| 能力 | 可查看的内容 |
| --- | --- |
| **试运行与扩展** | 先测量代表性试运行，再预测 CPU、内存及耗时，正式作业由调度器准入。 |
| **运行进展** | 查看主机资源、队列、实时进度、速率与可用的 ETA。 |
| **结果与溯源** | 保留命令、代码版本、参数、日志、校验过的产物及实际资源用量，终态回调回到提交任务的对话。 |
| **事件订阅** | Agent 可以等待 Compute 完成、资源空闲、Quota 恢复或 Runtime 上线，然后继续任务。资源准入由调度器负责。 |

可选的 [Quota Bridge](docs/quota-bridge.md) 为状态栏和调度提供额度读数，Provider 凭据保留在运行时上。Agent 通过 `multica guide` 按需获取操作指南。

### 让证据与对话相伴

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/dock-dark.png">
  <img src="https://cdn.jsdelivr.net/gh/hsianktin/multica-tree-diagram@8aa648443763fb48192c1b29903bf0f0a583d554/docs/assets/workspace-edition/dock-light.png" width="100%" alt="Issue 对话旁的 Markdown 报告，包含实验结果与复现命令">
</picture>

Agent 可以把 Markdown、PDF、图片和自包含 HTML 固定到对话侧栏。每个 Issue、研究节点、Main Agent 对话以及独立 Chat 都有各自的 Pin。

一次发布多个文件，或者持续更新同名预览。在消息中分享链接，读者便能直接打开对话里的相应文件。上传的快照无需绑定本地目录。

<sub>以上界面截图均来自使用演示数据的应用；首屏系统图展示了两种协调模式和证据反馈关系。</sub>

## 从目标到可验收的结果

1. **定义目标**，创建 Development 或 Research 项目，为 Manager 给出目标，并在 Project Home 写明验收标准。
2. **派发任务**，分别创建实现、独立测试及分析的 Issue 或研究分支，分配 Agent 和本地项目目录。
3. **运行计算**，先做试运行，再根据结果与资源估计提交规模更大的作业。
4. **整理证据**，把实验图、报告与复现命令发布至相关对话，交由 Manager 审查、要求补充或记录结论。
5. **继续推进**，保留对话、报告、产物与协作记录，支持下一轮研究。

例如，在 Agent 执行任务的环境中：

```sh
multica compute submit --class test --workload experiment \
  --output result.json -- python3 experiment.py 1000

multica issue pin publish results.png report.pdf --issue ISSUE_ID
```

[Compute 试运行教程](GETTING_STARTED.md#5-run-a-compute-pilot) 提供完全可复现的 Python 示例，[Super Agent 教程](GETTING_STARTED.md#build-your-first-tree-based-super-agent) 介绍如何组织研究树及协作。

## 快速开始

从当前版本的源码 checkout 或源码包构建。Linux/macOS 上需准备 Docker、Compose v2、Make、OpenSSL 和用于构建 CLI 的 Go。

**1. 启动工作区**

```sh
umask 077
make selfhost-build
```

打开 **[localhost:3000](http://localhost:3000)**，API 默认端口 8080。

**2. 连接运行时**

安装并登录支持的 Agent CLI（例如 Claude Code 或 Codex），再从当前版本源码构建并安装 Multica CLI。

```sh
make build
mkdir -p "$HOME/.local/bin"
install -m 755 server/bin/multica "$HOME/.local/bin/multica"
export PATH="$HOME/.local/bin:$PATH"

multica --profile workspace-edition setup self-host \
  --server-url http://localhost:8080 \
  --app-url http://localhost:3000
```

**3. 让 Agent 开始工作**

创建工作区和 Development 或 Research 项目，在已连接的运行时注册 Agent，再为它分配 Issue 或研究分支。

完整安装、登录、目录绑定、研究树、文件预览和计算示例见 [Getting Started](GETTING_STARTED.md)。上游安装器和预构建镜像对应上游 Multica 版本，请使用本分支源码。

## 更多文档

| 文档 | 内容 |
| --- | --- |
| [Getting Started](GETTING_STARTED.md) | 安装、运行时及首次任务 |
| [版本说明](RELEASE.md) | 特性、兼容性及升级 |
| [CLI 与 Daemon](CLI_AND_DAEMON.md) · [事件订阅](CLI_AND_DAEMON.md#event-subscriptions-for-agents) | 命令、任务执行、事件等待 |
| [Quota Bridge](docs/quota-bridge.md) | 可选额度桥接协议 |
| [自部署](SELF_HOSTING.md) · [高级配置](SELF_HOSTING_ADVANCED.md) | 部署与主机参数 |
| [上游文档](https://multica.ai/docs) | Multica 基础功能与社区 |

## 上游与许可证

Tree Diagram 是 [Multica（Multica, Inc.）](https://github.com/multica-ai/multica) 的独立定制分支，感谢上游贡献者。本版本保留原产品名称、标识、版权和署名。

本版本提供源码供使用和分发，并遵循完整的 [Multica License](LICENSE) 和 [NOTICE](NOTICE)，包括 Part I 中关于第三方托管、商业嵌入和品牌的附加条件。分发源码时请同时保留这两份文件。
