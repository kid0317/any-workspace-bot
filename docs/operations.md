# 运维与排障

从仓库根目录操作，或显式传绝对配置/env路径。单个飞书App只保留一个Receiver；不要把开发实例当旁路镜像。

```bash
./bot_controller.sh status
./bot_controller.sh doctor
./bot_controller.sh logs
./bot_controller.sh restart
./bot_controller.sh stop
```

`doctor`核对进程/构建、HTTP状态与ready；`healthz`仅证明活着。chat模式还要看有效App数量、connected_receivers、逐Profile readiness和实际模型回复。零App时`admin_idle`仅代表可管理，不代表飞书已接入。

## 常见失败

| 现象 | 检查 |
|---|---|
| setup拒绝已有文件 | 这是保护旧key/配置；编辑现有安装，不删除它来重复初始化 |
| 数据库连接失败 | host/端口、容器health、专用用户/授权host、env同名覆盖 |
| legacy_database_requires_offline_adoption | 不是空库，不能用普通migrate接管；走离线迁移 |
| 其他产品schema/账本无效 | 使用独立空库；不要自动清表或伪造迁移marker |
| systemctl --user不可用 | 检查用户manager/linger；也可先前台跑server验证 |
| Receiver身份/连接失败 | Bot启用、App是否已删除、Secret、应用发布/可见范围、平台网络 |
| 连上但不回复 | runtime.mode是否chat、精确@和接收权限、Profile/模型/登录态、当前Run/投递状态 |
| runtime_identity_mismatch | 核对固定Runtime版本/路径/hash，勿只改声明绕过校验 |
| 文件/文档权限失败 | 按返回缺失权限及对象访问范围修复；基础文本成功不代表文档可写 |

应用被平台删除时程序无法复活它；先在服务停止时或通过App CLI停用失效连接，保留资料并修复真实外部配置。不要悄悄换App身份或删历史。

## 安全重启

维护终端可用controller立即restart。若Agent正在飞书任务里安排服务重启，应使用绑定真实Run的延时请求，等最终回复sent后再倒计时：

```bash
.runtime/anybot service restart --after 1m --after-run RUN_ID
.runtime/anybot service restart-status --id TICKET_ID
.runtime/anybot service restart-cancel --id TICKET_ID
```

忙时顺延，不承诺平台长期断网时绝对无损。详情见[生命周期](runbook/app-lifecycle.md)。

## 备份和升级

备份MySQL一致性SQL、私有配置/env及全部密钥版本、Workspace文件、附件/输出、所用引擎的原生Session/认证状态。SQL和NativeID列表不能替代transcript与必要状态文件；共享认证目录还承载其他进程时不要整目录覆盖恢复。

升级前记录版本与备份，停止当前服务，获取源码，构建同一代server/CLI，正常启动并检查Schema、有效App、NativeID和真实回复。已有编号迁移不能修改。不要同时启两个实例验证同一App，也不要自动重放unknown动作。

不要删除活动数据库volume或Workspace来“清理旧版本”。Compose示例的MySQL数据在命名volume；从其他部署迁移时可能还在原路径，先核实实际挂载。

## 开机启动

Linux首次controller start后可执行`systemctl --user enable any-workspace-bot-dev.service`。名称含dev只是历史约定。DB容器由自身restart策略管理，已有MySQL则由其服务管理；Bot不是MySQL进程管理器。整机重启和登录存储行为需在你的环境单独验证。

恢复不明在途Run使用[确认恢复与诊断CLI](runbook/recovery-and-diagnostics.md)，保持证据，不把手工改DB状态当作外部动作已成功。
