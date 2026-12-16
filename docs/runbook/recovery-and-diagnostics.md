# 确认恢复与本机诊断

Run的`needs_review`表示该次执行或外部结果未确认，仅作为历史记录；不会锁住整个频道，也不要求人工解锁后才能发新消息。旧任务不会自动重跑，后续新消息正常排队。真正尚在执行/停止的任务继续占用当前worker，结束后自动处理队列；`/status`显示当前执行状态及最近任务的未确认结果。

服务重启时保留未确认Run、原投递结果和历史，自动清除旧版本遗留的频道控制标记。核查某次未确认任务时，可通过轨迹与实际资源检查其副作用，避免人工重复执行。原Native绑定按兼容续接规则保留，不因历史结果未确认而自动清空上下文。

下面的`channel recover`仅供兼容旧数据的精确维护，日常使用不需要执行：

```bash
.runtime/anybot --config PRIVATE_CONFIG --env-file PRIVATE_ENV channel recover \
  --app APP_NAME_OR_ID --channel CHANNEL_ID --expected-run EXACT_RUN_ID \
  --confirm-stopped --confirm-effects-reviewed
```

若旧数据尚无Run，显式用`--expected-run none`匹配NULL标记；省略expected-run不接受。陈旧ID、错App/频道、当前活跃执行/队列均拒绝。该兼容操作保留原未知效果/投递结果，不标成功。

每个真实Run有一份私有`run-events/RUN_ID.ndjson`，记录原生请求/响应、事件与实际终态，已剥离已知运行Secret；没有外部Trace上传。`anybot history record --ref run:RUN_ID`沿原分片查询给出轨迹和来源路径。同会话累计Usage仅合计真实报告，缺失不估算，/status和Run历史可查。

Script计划的完整stdout/stderr分别保存在私有script-output子目录；本机文件同样过滤已知Secret，有限预览明确截断。路径、实际保存字节数及Run关联在同一轨迹中，通过history查询定位后由Agent用本机文件工具读取，不把大日志全文塞入飞书。公开进展卡片预算内显示最近阶段，完整过程保存在本机历史；不将private reasoning投到卡片。
