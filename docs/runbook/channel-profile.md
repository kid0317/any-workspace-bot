# 群聊Profile与热加载

同一个App下，每个群默认继承App当前Profile；独立设置只影响这个App+群。单聊保持App配置。群配置存在chat_groups，重启后保留；Profile alias引用现有Runtime、Provider、凭据及Agent设置，不复制Key。

## CLI与自然语言

全局`--config`、`--env-file`放在命令之前，默认本项目开发配置。CLI连接已有运行服务，复用本机控制面认证，凭据不进入参数或Prompt。

```bash
.runtime/anybot channel profile options
.runtime/anybot channel profile show --app APP_NAME_OR_ID --channel CHANNEL_ID
.runtime/anybot channel profile set --app APP_NAME_OR_ID --channel CHANNEL_ID --profile codex-glm --effort high
.runtime/anybot channel profile set --app APP_NAME_OR_ID --channel CHANNEL_ID --engine claude --provider deepseek --model deepseek-v4.1-flash-1017
.runtime/anybot channel profile set --app APP_NAME_OR_ID --channel CHANNEL_ID --effort ''
.runtime/anybot channel profile inherit --app APP_NAME_OR_ID --channel CHANNEL_ID
```

CHANNEL_ID是宿主频道ID，不能拿单聊sender ID或飞书chat_id代替。Agent每Run得到真实当前App/channel及完整命令，不需用户查库。`show`提供source、alias、effective、version和existing_session；后者是已存在会话的快照，可能与下一批有效配置不同。

直接选`--profile`会清除原覆盖，可再指定model/effort/tool-catalog。无显式profile时engine/provider/model筛选已声明路线，歧义报错后用options选alias；显式profile+model才覆盖该路线模型，按Provider目录校验。只修改effort时固定当前路线为独立基线；空值表示Runtime默认，省略则保留Profile/原覆盖。完整Agent参数通过已配置Profile获得，不接受任意认证路径或密钥。

安装全局Skill：`python3 scripts/install_channel_profile_skill.py`；核对加`--check`。群内可说“当前群可以选择哪些模型和思考强度”“把当前群改成profile claude-glm，high”“恢复继承App”。三个Runtime经本轮Host提供Skill路径和CLI范围，Agent读Skill后查询/修改并独立show。options是已配置路线，不能据此宣称所有原生会员账号都已实测。

## 生效与会话

群设置成功后立即对下一批生效，无需重启；已开始Run继续原配置并完整回复，已排队尚未开始的消息在执行起点读取最新配置。附件也用本批次快照准备。Profile不变继续同NativeID；改变则复用既有会话切换逻辑，归档旧Session并新建，不跨引擎拼接上下文。旧历史可用history查询。

计划创建时保存实际Session的Profile/Workspace/Catalog；已有计划按原快照执行，不随群/App新默认改变。需改变计划时显式更新计划。

## App与目录热加载

```bash
.runtime/anybot app update --app APP_NAME_OR_ID --profile codex-deepseek
.runtime/anybot config reload
.runtime/anybot profile set --name codex-glm --effort high
```

`config reload`加载provider_connections、engine_profiles、model_catalog、app_profiles，并激活仅Profile变更的App pending。已管理App alias优先于YAML；要换默认用app update+reload。S15起profile set与三对象CRUD共用在线校验/保存/热发布路径，结果带saved/reloaded；服务不可用或候选无效时不写文件。完整定义增改查删见[配置管理](config-management.md)，不顺带激活其他App pending。

候选先校验App默认/群引用/Runtime，成功后替换进程内配置；失败保留当前有效配置。没有跨文件/DB/所有外部状态的全局事务，低频失败修正后重试。已有Run和旧计划快照不改。

自用场景允许切换期间短暂不可用；Agent应说明未确认生效，建议等待约2分钟再查询/请求，不盲重放未知结果。不增加无缝切换协议或自动补偿。

数据库、监听、预算/语音、App凭据/身份/Workspace/模式/群触发/启停等仍走已有controller重启；混合pending不部分静默应用。Provider Key变化应更新credential_version使新Profile指纹隔离，或按生命周期流程重启；不把文件保存等同于已运行配置。没有文件Watcher或新服务。

## 运行与恢复

升级前先备份，再通过controller停止服务、执行现有追加迁移并启动，核验唯一Receiver与当前build。CLI错误不修改原覆盖；错误Profile不自动回退App/其他引擎。回到App使用inherit；无需修改旧Session或计划JSON。
