# 架构

Any Workspace Bot是单机、个人运营的服务：Go负责产品编排，MySQL持久化；Codex通过官方App Server，Claude/Antigravity通过薄Runner接入。API与原生登录沿各自明确路线，不用同一认证文件替代不同引擎。

消息经飞书Receiver规范化并写receipt，同App频道FIFO，跨频道并行。Run开始时冻结App/群有效Profile、Workspace与工具目录。Session保存NativeID和状态根；兼容续接沿原ID，配置变化时归档旧会话并保留历史。

终态与投递分账：模型成功但飞书发送失败，不等同于用户已收到。工具按App/频道/Run绑定，具备幂等、preview/apply及外部结果未知的保留状态。未知副作用不自动重放。群历史按实际Agent启动游标注入，静默文件保存复用同一下载账本。

计划Prompt使用独立Session，不覆盖互动绑定；计划版本保留创建时的Profile/Workspace/Catalog快照。Script计划需显式打开，以服务OS身份执行。生命周期CLI复用本机控制面、controller和已有队列状态，不增加分布式锁或消息队列服务。

## 代码布局

| 路径 | 内容 |
|---|---|
| cmd/server | 产品服务、HTTP状态/本机控制面、组件生命周期 |
| cmd/anybot | 管理CLI：App、Provider/模型/Profile、群、历史、服务 |
| cmd/anybot-migrate | 显式离线迁移入口 |
| cmd/anybot-bridge / anybot-remote | 可选Codex私有远端进程传输 |
| internal/worker / conversation | FIFO、Run、会话、执行与回复投递 |
| internal/enginegateway / adapters | 引擎合同、事件、身份、运行上下文与适配器 |
| internal/storage / migrations | MySQL状态、版本、持久化及追加迁移 |
| internal/feishu / feishuaction | 长连接、格式转换、消息/文档工具 |
| internal/schedule / history | 计划、Script、只读历史 |
| internal/adoption | 旧schema冻结、备份、映射、原Native续接及启用gate |
| runners | Claude SDK、Antigravity SDK/ACP和共享协议 |
| scripts / skills | 安装、检查、controller测试、回复/群Profile Skill |
| deploy | 可选数据库、Bot和bridge容器定义 |

新安装只接受空库或可核验Anybot迁移账本的已有库；系统库/未知产品schema/旧Codex库不能被普通启动接管。旧迁移必须通过[R22离线步骤](sop/offline-migration.md)，冻结有效Native集合，代表性真实消息续接并GET后才能正常启用。

本系统的本机执行权限很宽，见[SECURITY](../SECURITY.md)。它不实现公网SaaS多租户认证、OS沙箱、跨主机高可用或统一Goal平台。
