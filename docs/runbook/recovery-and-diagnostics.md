# 确认恢复与本机诊断

needs_review表示停止或外部副作用尚未核对。先确认实际执行已停、核查发送/文件/其他外部动作，避免重复操作；服务不会自动重放旧unknown。

```bash
.runtime/anybot --config PRIVATE_CONFIG --env-file PRIVATE_ENV channel recover \
  --app APP_NAME_OR_ID --channel CHANNEL_ID --expected-run EXACT_RUN_ID \
  --confirm-stopped --confirm-effects-reviewed
```

附件准备阶段尚无Run时，显式用`--expected-run none`匹配NULL屏障；省略expected-run不接受。陈旧ID、错App/频道、当前活跃执行/队列均拒绝。成功仅解目标频道屏障并同步本机Worker；残留running/starting DB状态归为needs_review，保留原未知效果/投递结果，不标成功。随后发送新消息或按正常/new流程操作。

每个真实Run有一份私有`run-events/RUN_ID.ndjson`，记录原生请求/响应、事件与实际终态，已剥离已知运行Secret；没有外部Trace上传。`anybot history record --ref run:RUN_ID`沿原分片查询给出轨迹和来源路径。同会话累计Usage仅合计真实报告，缺失不估算，/status和Run历史可查。

Script计划的完整stdout/stderr分别保存在私有script-output子目录；本机文件同样过滤已知Secret，有限预览明确截断。路径、实际保存字节数及Run关联在同一轨迹中，通过history查询定位后由Agent用本机文件工具读取，不把大日志全文塞入飞书。公开进展卡片预算内显示最近阶段，完整过程保存在本机历史；不将private reasoning投到卡片。
