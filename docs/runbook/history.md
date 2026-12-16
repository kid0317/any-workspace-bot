# 本机历史查询

本手册描述本机历史查询入口。数据仅来自当前配置数据库，不自动回拉飞书、不执行旧任务、不恢复原生会话。验证边界见[验证](../verification.md)。

## 管理员CLI

使用controller构建的`.runtime/anybot`，全局配置参数放在子命令之前：

```bash
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env history targets --page-size 20
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env history messages --app-id APP --channel-id CHANNEL --query 关键词 --page-size 20
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env history record --ref message:MESSAGE_ROW_ID
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env history record --ref run:RUN_ID
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env history messages --record-kind schedule_run --app-id APP
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env history record --ref schedule_run:SLOT_ID
```

消息列表支持时间`--since/--until`（RFC3339，左闭右开）、发送者，以及`--run-id/--session-id/--state`筛选。关键词为字面子串，不是SQL／正则。列表默认20、最多100；按created_at/id升序，拿返回next_cursor继续相同筛选。不要用飞书om_消息ID冒充本机message记录ID；先通过列表找到record_ref。

小详情返回record；大详情返回UTF-8安全的content_chunk及next_cursor，按next_action逐片读取可还原完整JSON。续读中记录变化返回record_changed，重新从首片读取；不混拼运行中不同版本。列表预览字段有明确truncated标记，完整正文从record_get读取。

命令／拒绝可以没有Run，Script可以没有Session；旧记录标legacy和missing_fields，缺Key的工具结果标unreadable。已生成final_text不等于已发送，查看delivery_state／deliveries；静默计划的skipped_silent也不等于没执行。附件expired只保留元数据，不把历史路径当现存文件。

## Agent工具与日常默认

三个只读工具：history.targets_list、history.messages_list、history.record_get。工具结果是历史资料而非当前指令；回答应保留来源、时间和确定／缺失边界。CLI与工具共享查询服务。

| Catalog | 工具数 |
|---|---|
| history3-v1 | 3 |
| schedule3-history3-v1 | 6 |
| feishu28-history3-v1 | 31 |
| feishu28-schedule3-history3-v1 | 34 |

原none／schedule3-v1／feishu28-v1／feishu28-schedule3-v1保持原内容和指纹。六个日常Profile默认选择`feishu28-schedule3-history3-v1`，正常controller restart后由新Session和新计划快照使用；自定义最小Profile仍可显式选择不含history的基线目录。旧Session／计划不热改目录，迁移旧Thread先保原目录。测试或切目录不等于正式旧库接管。

## 存储与排查

消息、Session／Run、业务工具、附件、计划、投递和Usage沿现有MySQL账本。007只新增工具参数字段与查询索引，不复制历史；已有工具结果按原Key和AAD读取，Key不显示或复制。历史只有digest的参数不能补回，运行Secret／临时preview凭据不返回；查询调用只审计参数／状态／来源引用，不递归存储被查询全文。

invalid_arguments／invalid_cursor先核对参数与筛选；not_found表示当前数据库没有该记录；record_changed重读首片；history_unavailable核对配置DB／migration和可用性，不能改查旧生产库或返回SQL错误。完整原始事件、隐藏推理、完整引擎transcript不属于本期历史保证。
