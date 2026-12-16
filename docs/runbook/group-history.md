# 群触发与增量上下文

群触发支持all和mention_only；默认all，单聊不受群模式影响。验证边界见[验证](../verification.md)。

## 切换

确认配置、数据库与精确本地App ID，先正常停止服务，避免旧配置下的在途请求：

```bash
./bot_controller.sh stop
./.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env app group-mode --app-id LOCAL_APP_ID --mode mention_only
./bot_controller.sh start
```

恢复时使用`--mode all`。all→mention_only从本次启用开始收集；同值重复设置不清已积累历史。配置生效后在群精确@当前Bot发送`/status`，核对显示模式及当前build／PID和唯一Receiver。单聊/status不要求@。

## 行为与边界

mention_only下普通成员及群内其他Bot未@的正文和支持资源作为被动历史静默入库，附件即时复用下载账本归档，不执行命令、不回复或启动模型；自己的消息仍忽略。all模式的其他Bot仍须精确@才触发，避免自动互答。Bot来源的真实验证标明来源，不能据此推断真人的非@消息接收权限。只有@、无正文或附件时不启动；平台还须允许接收对应非@群消息。

实际@触发在同频道FIFO执行位置取得未消费范围，带原消息ID／发送者／时间及文图顺序，当前要求另传一次；历史命令只作资料。同App不同群、不同App互不混用。顺序按接收事务入库序号，平台时间另保留，延迟事件不回插已消费范围。008迁移前记录仍可S07查询，不自动注入。

每次最多最近20条、正文32000字符及4个历史资源，超限明确标记省略并给S07查询方法。历史／当前原生图片合计超5MiB时，图片全部保留为文件路径；不换模型、不做自动摘要。资源准备复用S05的大小／类型限制和原Workspace快照，使用原始消息ID下载。超期未下载／已丢失的资源明确不可用；临时准备失败则整次不启动、不消费历史，下次@可重试。已保存ready文件复用，活跃Session所用历史文件受现有保留机制保护。

## 核查与失败

`history record --ref run:RUN_ID`中的`group_history_json`给出After／Through、区间总条数、实际选择的message IDs及省略计数；消息原文仍用S07查询。历史receipt保持原状态，只有当前触发关联Run。

游标和Run.running在同一事务、仅真实run_started后更新；模型未启动不消费，已启动后失败不自动重放。/new、正常重启都保留游标与原文；内存排队任务仍按原规则标interrupted，不补跑。定位失败先查receipt.reason／Run.error_code、具体资源和当前日志，不重复未知副作用。需要重试发新消息，不能改旧receipt伪装平台输入。
