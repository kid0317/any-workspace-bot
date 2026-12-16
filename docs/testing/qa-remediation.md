# 产品QA修复与验证记录

日期：2026-12-16。范围：[产品测试设计](product-test-design.md)发现的四项实现/指引缺陷，以及相关回归。原始消息、凭据、数据库和运行轨迹保留在维护者私有档案。

## 修复

| 问题 | 现在的行为 | 本轮验证 |
|---|---|---|
| Codex取消回合后，终端命令仍继续运行 | 回合开始前记录该Thread的终端基线；取消后只终止新增终端，分页复查确认消失。无法确认时进入needs_review，保留共享引擎池 | 协议/竞态/错误分支单测；真实原生Codex取消命令、PID退出及延后副作用检查 |
| Script没有Native Session，最近状态读取失败 | RecentRun接受合法SQL NULL，仍不创建虚假Session或替换互动绑定 | NULL回归规格先失败后通过；真实MySQL→计划服务→Claim→Worker→ScriptExecutor→状态读取 |
| 全App停用时，有效工具key未初始化，群Profile管理失败 | chat组合阶段一次准备原有key，不依赖启用App的数量 | 真实admin_idle CLI设置/查询/继承；缺失、非法key拒绝且不落盘 |
| 最小安装指引在db-only执行模型/Profile管理 | 数据库自检后切换chat/admin_idle再在线管理 | 零Profile/零App真实启动与model/profile create/check，0 Receiver，无模型turn |

取消机制使用固定Codex CLI 0.166.0的实验性[Thread后台终端接口](https://learn.chatgpt.com/docs/app-server#clean-background-terminals)。实证还确认：本轮Adapter关闭前，旧后台终端仍存活，另一Thread继续可用，原NativeID能够续接。该机制不撤销已完成的外部写入，也不承诺管理任意脱离原生终端的守护进程。

## 已执行的检查

- Go build、vet、race全量通过；结合独立MySQL的storage/application/history/schedule/adoption补测，共400个唯一顶层测试通过、0失败。另3个条件测试跳过：两个额外原生live规格、一个SDK子进程辅助测试；跳过不计通过。
- Python runner 24项通过（其中1项在固定Antigravity venv补跑）、setup 2项、Linux controller 28项、macOS controller结构1项，共55个唯一检查；另完成Darwin arm64服务构建，不代表macOS实机验收。
- 隔离服务的首次安装、配置管理、群覆盖/继承、App生命周期、进程重启持久化和数据库故障readiness检查完成。合成App的生命周期在db-only验证，未使用伪造凭据连接飞书。
- 三个独立审查节点已完成；公开树/可达历史的明显凭据、忽略规则与Markdown链接扫描通过。这不是完整安全审计。

## 发布状态与边界

代码层的四项缺陷已有修复后证据。修复后二进制的业务服务更新及真实飞书代表回归尚待运行更新授权，当前不能宣称线上修复交付或最终发布验收完成；原有服务仍运行旧构建。

后续最小真实回归为：原会话文本续接、短任务取消、双图加文字、文件回传、短语音资源、可用工具范围内的QA文档和Script执行后状态。只使用已授权测试群与新建QA资源，不重置原Thread、升级其Catalog或修改日常计划来制造通过。

原测试的外部条件仍须分别披露：真人文件入站、客户端实际呈现/播放、Claude原生会员和其他OS实机未因此获得验收。Bot平台未保留file_key的构造消息不算框架已收到文件；模型一次回答遗漏也不直接等同传输丢项。
