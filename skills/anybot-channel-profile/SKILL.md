---
name: anybot-channel-profile
description: 查询或修改当前飞书群的引擎、Provider、模型、思考强度与Agent Profile，或恢复继承App。
---
# 当前群 Agent 配置

当用户询问本群用什么配置、支持哪些模型/引擎/Provider/思考强度，或要求修改、恢复继承时，使用宿主本轮提供的真实CLI命令与App/channel；不要从聊天历史猜ID，不要读取凭据、直写数据库或修改YAML。

1. 先执行 `show`。查询可选值或要切换路线时执行 `options`，只报告返回的已配置路线和努力值；这表示配置有效，不代表会员账号或所有模型已经实测。不要编造选项。
2. 用户明确指定配置时执行 `set`，支持 `--profile ALIAS`；也支持 `--engine ENGINE --provider PROVIDER --model MODEL` 筛选已有路线。歧义时展示候选并请用户选定。显式profile时可以通过 `--model MODEL` 覆盖该路线模型，须由服务校验Provider目录。
3. `--effort high` 等按options允许值；`--effort ''` 恢复Runtime默认。只传effort时以当前路线为独立基线。可选 `--tool-catalog CATALOG`；完整Agent设置通过已声明Profile选择。切换Profile会清除原有覆盖项。
4. “跟随App/恢复默认/恢复继承”执行 `inherit`，清除本群所有覆盖。
5. 修改后再独立执行 `show`，确认source、alias、effective及version；失败不宣称成功，不换其他路线兜底。回答需说明当前回复仍由原配置完成，新设置从下一批消息生效；如果Profile发生改变，将新建会话，旧历史保留可查询。

服务忙、配置切换中或暂时请求失败时，直接说明尚未确认生效，建议等待约2分钟后重新查询或请求；不要盲重试、重发未知结果的修改或编写补偿脚本。普通低频失败允许用户稍后再试。

配置只影响宿主指定的当前App+群。`existing_session`是已有会话快照，可能与下一批使用的`effective`不同，不能混淆。其他群、单聊、其他App、正在运行的任务和旧计划快照均不随此命令改写。
