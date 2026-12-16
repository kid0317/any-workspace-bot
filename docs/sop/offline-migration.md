# 原Codex Bot批量停机迁移

触发：用户明确要求实际迁移旧部署，或开发/演练离线迁移。维护者：本仓库操作者。架构见[概览](../architecture.md)；入口为`scripts/migrate_from_codex.sh`（构建并执行anybot-migrate）。开发脚本/写文档不等于授权现在停旧服务或改旧库。

## 1. 范围与前置

同机MySQL旧业务表增量接管，记录不删、不重编号；只新增所需awb表及映射。可先一致性克隆到用户指定的独立库并保留旧库：逐表主键/全字段比对、记录确切运营修正，再以明确指向克隆库的私有等价Source配置check冻结；原配置/原SQL另备份。整套旧Receiver/Scheduler停机，不做CDC、在线平滑或新旧双写迁移。核实旧仓库/配置、DB和schema checksum、Runtime/Provider/模型/CWD/状态根、全部App/频道/计划及稳定key版本；保留旧程序版本与可恢复备份位置。

停服前先逐App检查tenant凭据和bot身份，识别平台已删除/原已失效项，不能到全量启动才发现一个坏App阻断其余。保留其资料和原生有效Thread，不把平台App删除改写为Thread无效；需停用连接时精确记录App/列/条件/before-after，不自动换新身份。提前核算备份、克隆和失败快照空间，确认旧runtime目录是否包含Docker数据库卷；SQL一致性dump不复制原始mysql-data/socket。

源须先完成旧006/007本机明文数据转换；当前旧程序正常启动启用Schedule时会执行该转换，新计划也直接存明文。check在冻结/DDL之前核对task、task-run及成功tool-result待转换数，非零明确拒绝并提示先以旧版正常启动完成转换后重新check；不丢记录、不猜Owner、不另建解密平台，也不宣称能直接接管尚未转换的源。

## 2. check与冻结

首次命令需显式`--check --manifest /absolute/private/manifest.json --expected-database EXACT_NAME --config EQUIVALENT_NEW_TEMPLATE --env-file TARGET_ENV --source-root OLD_ROOT --source-config OLD_CONFIG --source-env-file OLD_ENV --base-profile EQUIVALENT_ALIAS --cases PRIVATE_CASES_JSON`。template提供等价原Runtime/Provider/URL/API协议/认证引用与状态根，工具按原App ID批量生成Profile与target.generated.yaml；缺原状态/认证或路线不等价即拒绝。必要结果/附件目录用重复`--resource-root`指定；ready附件及原状态根自动盘点。cases只包含授权的真实验证App/chat/sender/精确输入、预期原记忆与原NativeID，不写入Git。

先运行目标脚本`--check`盘点，操作者经旧controller正常停服并收口在途任务/claim，再复核冻结manifest。有效Session以旧部署能否恢复为准，保存原Thread、归属、配置与旧恢复证据；旧可恢复而新不兼容必须计迁移失败，不能事后剔除以过验收。缺状态/认证等原有缺口单列，不声称修复了原本丢失的数据。

## 3. backup与apply

之后每个动作使用同一`--manifest ... --expected-database EXACT_NAME --confirm-source-stopped`，顺序`--backup`、`--apply`；重复apply校验同一映射，冲突不覆盖。源登录文件仅随完整状态根进入私有备份，恢复回原位置，不装入另一Runtime。source/target config/env、原runtime/controller/schema和SQL都保留；不得打印或提交备份内容。

`--apply`确认旧写入已停止；备份失败或旧进程仍运行则拒绝。备份包括一致性SQL、配置、所有旧密钥版本、Runtime状态/transcript、附件/结果文件与文件校验清单，权限设为本机私有；只有SQL或只有Thread ID都不是完整备份。Runtime可执行入口若为symlink，备份真实普通文件并记录原link/target及固定hash；不复制整个node_modules。等价旧App共用完整路线相同的生成alias，不改Profile指纹算法。

共享CODEX_HOME还承载其他会话时，可重复`--shared-native-file ABS_FILE`明确原有效Thread文件和必要auth/config/规则；所有冻结NativeID必须有对应原transcript，auth/config必须在清单。附加`--resource-root`保存一致性SQLite索引快照；大型thread_history可仅选冻结Thread行，不复制其他会话worktrees/cache。manifest记录此模式并禁止通用--restore；回退使用保留原库和确切入口恢复，保留共享根合法新增turn，不能整目录/全局SQLite覆盖其他会话。

按源ID与唯一键批量建立App/Profile、Session binding、Task快照及旧receipt映射。保留旧ID/内容/关联、Owner HMAC/密文key版本和飞书URL；不猜用户身份，不让新Profile重路由旧计划。重跑只校验/补齐同一映射，冲突报差异不覆盖。配置首次等价映射激活时保留原Thread绑定。

## 4. verify与正常启用

未verified的普通启动会拒绝。用`ANYBOT_CONFIG=.../target.generated.yaml ANYBOT_ENV_FILE=... ANYBOT_MODE=chat ANYBOT_MIGRATION_VERIFY=1 ./bot_controller.sh start`启动受限验证服务，只连cases对应App，禁普通消息和Scheduler。完成指定真实消息并正常stop，再执行`--verify`；独立GET与原Session/native身份/全有效集合resume都通过才生成verified代数。

`--verify`对原记录数量、主键/摘要和关联核验；允许的停机收口变化及验证新增Run/消息/Usage分别记录，不混入原基线。验证重投旧完成事件不会再产生Run/副作用。

显式migration_verify入口保持普通Receiver/Scheduler关闭，仅接收manifest指定的验证App/消息并带migration_id记账；所有冻结有效Thread同配置/状态根进行不提交新Prompt的resume检查，并对代表性会话做真实上下文续接。验证专属通路退出确认后才标verified；失败不自动新建Thread、清指针或把新不兼容改为“旧无效”。

首次正常controller启动检查migration_id、基线、Profile/CWD/状态根位置指纹和验证代数；pending App变更须先处理，不能在校验后偷偷发布。applied未verified或关键条件变动就拒绝普通接收/调度；只有chat模式成功启动才activated，db-only/observe或启动失败保留gate，后续正常运行遵守配置版本规则。保留原Catalog，任何会触发archive/start的目录升级另作迁移后显式操作；不自动续跑在途Goal、内存队列或错过Cron。

## 5. 恢复与准出

失败保持服务停止、保存原数据与差异。`--restore`另需`--confirm-restore`，只在新服务停止、确认备份后新增数据的保存/处置后由维护者显式执行；工具先将当前完整SQL和资源保存到before-restore，再恢复原SQL/配置/状态根，用旧controller启动。不得自动覆盖未知新增数据；只将完整Runtime/Provider/认证配置已证明兼容的App/计划交回旧服务，不能把Codex×GLM/DeepSeek隐式改回OpenAI。旧版本原有的API投影问题分开记录；原生上下文正确与旧飞书正文可见性不能混为同一断言。

完成证据：完整旧数据/状态校验、批量映射与重跑幂等、旧事件去重、冻结有效Session全部同ID恢复、代表性旧来源飞书上下文连续、正常重启和核心真实消息GET、可恢复原部署。任何必要项缺失不标迁移成功；32资料/31有效Receiver等外部失效边界须分开写。私有备份保留到明确确认，不上传仓库或飞书；交付报告只含必要脱敏摘要和位置引用。切换后核实controller/CLI实际目标与新旧unit自启状态；若仍复用旧仓库中的MySQL活动卷，明确其位置，不把旧目录当可删除的纯程序。
