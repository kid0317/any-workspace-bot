# 运行态与外部验收

代码检查与已运行服务是不同状态。运行变更前确认授权范围、目标checkout/config/env/DB、当前PID/构建、有效App、Native绑定和需要保留的key；不全局杀引擎进程、不对同一App开两个Receiver。

维护使用当前项目controller，正常stop/build/start/restart并检查新PID、版本、Schema、模式、逐Profile readiness和Receiver数量。healthz只是存活；db-only、observe和真实chat不可互相冒称。

## 真实消息

在专用获准会话发送新输入，记录入站message_id→receipt→Run/原生身份→delivery slots，并独立GET回复/资源。新功能与相关历史核心场景分别验证；失败/unknown先查外部状态，不盲重发。

可用另一个已在专用群内的机器人精确@被测Bot驱动，必须经飞书真实消息与本项目Receiver进入。先核实Bot间事件权限、群成员与sender身份，回复GET通过才算闭环；Bot来源不能代替真人非@消息证明。不要通过合成worker调用、复制DB行或随意拉其他人的机器人入群来制造验收。

取消/超时回归要独立核对本轮受控命令的退出状态及延后副作用；模型回合中断、Run cancelled或一条确认消息都不证明终端子命令已经停止。只清理本轮可确认归属的进程，不终止共享引擎池来制造通过。

Script无Native Session是合法状态；除执行终态外，还须核对最近Run/状态读取，避免NULL关联仅在真实SQL中失败。用Bot构造混合附件时先GET确认平台确实保留资源，缺资源不能冒称框架已接收；文档写入未执行时查实际工具/工作区规则，不只采信模型自述。

## 数据与恢复

普通Agent用绑定工具管理飞书与计划，不直写Bot数据库。管理员必要修复需精确定位行/Owner/版本，备份并使用条件更新和回读；不能改状态冒充已执行/已发送。迁移统一走[离线迁移](offline-migration.md)，不清指针/新建Thread冒充旧上下文恢复。

报告区分程序构建/测试、真实Engine、外部投递/readback与部署结果；私有原文留本机，公开只给范围和脱敏摘要。
