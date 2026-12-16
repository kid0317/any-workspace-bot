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

代码层的四项缺陷已有修复后证据。用户随后授权更新运行服务，维护者已完成实际启动、完整延迟重启和专用群真实Receiver→模型→投递GET的两轮记忆、取消后接续验证；停止后本轮命令退出、延后副作用未发生，原NativeID保持。

恢复过程中另修复了开机数据库稍晚就绪时的启动重试、独立重启helper的PATH丢失，以及RPC管道写入绕过context超时的问题。Linux unit使用on-failure/10s，正常stop不复活；helper只显式传PATH，不复制凭据。真实管道背压、主动cancel、写门闩等待和预取消规格先失败后通过；部分帧写失败后禁止继续写、不重放、不杀共享引擎池。

按用户新决策，已移除历史异常造成的持久频道封锁：Run未知结果仅留历史，后续新输入无需人工解锁；真实任务未退出时仍按同频道串行处理，结束后自动继续。启动自动清旧控制标记，保留未知Run与原Native。legacy recover仅作旧数据兼容。没有把未知结果改为成功，也不补跑旧任务。

本次最终代码的Go全量build/vet/race通过，394个默认顶层测试通过；独立MySQL补11项，合并405个唯一顶层通过，3个条件测试未执行。controller 28项及独立真实systemd重试/stop探针通过。只在已授权群与新建QA资源中验证，没有清原Thread或升级其Catalog。

原测试的外部条件仍须分别披露：真人文件入站、客户端实际呈现/播放、Claude原生会员和其他OS实机未因此获得验收。Bot平台未保留file_key的构造消息不算框架已收到文件；模型一次回答遗漏也不直接等同传输丢项。
