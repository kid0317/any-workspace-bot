# 多引擎 Workspace 规范化

触发：新Workspace接入、指令/Skill加载错误、计划/历史/工具漂移或复现用户假成功。维护者：本仓库操作者。目标是当前规则、实际加载、工具能力与运行数据一致，而非统一改名为Codex。

## 1. 明确事实与范围

用户当前指令和项目需求为行为合同；代码、配置、DB、进程、工具Schema证明实际状态。两者不一致要报告差距，不能用实现缺陷覆盖需求。历史参考、旧Prompt、YAML和过期README不能替代当前配置；Runtime不因目录里存在文件就必定加载。

限定确切Workspace、App/Profile和频道；先读其根及子目录AGENTS、当前指令入口、Skill索引、已有记忆/任务索引。检查dirty work并备份将修改的控制面。只记录必要业务证据，凭据和无关聊天不进入报告。

## 2. 只读盘点

覆盖AGENTS/CLAUDE/Google运行入口、.agents/.claude相关Skills、按需memory、active脚本/模板/任务引用、App配置、Catalog版本、MySQL计划/claim及Engine健康。只扫描可执行/当前声明，provider关键词出现在禁令或历史资料里不等于缺陷。未知CLI先读代码；去除Secret并用无网络环境检查参数解析，不能假定--help没有外部副作用。

差距分为加载、能力、状态、路径、实现和上下文膨胀。明确当前事实/历史/推断/待验证；保留历史资产但与active入口分开。Script/Tool/Task的succeeded不能代替业务完成。

## 3. 规范化当前入口

- 每个Workspace有精简的业务规则主源；引擎专属入口按真实加载合同引用/映射，不覆盖用户现有文件，不默认移除CLAUDE.md或把Claude Skill判为遗留。
- 通用Skill资源优先复用.agents结构，若Engine需专属入口则根据P0配置受控入口并查一致性，不假设所有SDK会发现同一路径。入口写触发/流程/约束，长参考放支持目录。
- 记忆为按需导航，不宣称自动注入；只改用户授权的项目知识，不触碰全局跨会话记忆库。当前状态附日期/来源，流水与历史留在记录中。
- 使用当前工具canonical名、Schema及输入manifest的真实附件路径；App/接收人由宿主绑定，不能由模型硬编码路由ID。
- 旧Bot生成的Skill若将基础工具示例写成固定白名单，先核对其来源与本轮实际暴露的Schema，再更新过时说明；保留业务权限和宿主绑定限制。修改Skill不会升级旧Native Thread的工具集，不能擅自清会话或伪造未暴露的工具。
- 计划由schedule.list_own/create/update管理，停用用enabled=false和返回的id/version；YAML仅在明确支持时作导入资料，不作为当前调度真相。
- 全局Skill保留原.agents/.codex/.claude源目录；跨Runtime不能假定自动发现。宿主按需给出真实来源索引，冲突用来源限定名、裸名按项目/当前Runtime来源优先。Claude可用不带settings/MCP/认证的额外project view（skills_path指向view/.claude/skills、SDK add_dirs启用project来源），核对能力广告及真实Skill调用；AGY原生可按显式索引读取，API走skills_paths。Codex原生不重复全局规则，仅补其原目录外来源。MCP/插件及认证不跨引擎盲目复制。
- 文件写后读回；必要时对单个业务文件原子替换，不建立跨App/Workspace全局锁，也不为规范化串行化所有引擎。

## 4. 状态或数据修复

日常Agent不直接写Bot MySQL。管理员范围内修复先定位精确行/Owner/版本，备份并设计条件更新/rollback dry-run；真实写入按本次授权及停机边界执行。Owner/App/channel等字段关联旧HMAC/AAD时，先核实所有派生关系；不能只改外键声称完成。迁移旧部署统一走[批量停机迁移](offline-migration.md)，不把直接SQL修复变成替代迁移脚本的日常流程。

## 5. 验证与历史反例

| 验证项 | 完成证据 | 不充分证据 |
|---|---|---|
| 指令加载 | 目标Engine/Profile的隔离新会话实际报告入口/规则 | 文件存在、旧Codex报告 |
| Skill发现与语义 | 可用validator+实际发现，参数/路径/描述审查 | 只统计SKILL.md或frontmatter合法 |
| 脚本 | 语法/相关回归及无Secret无网络smoke | import或--help成功 |
| 计划 | Owner范围内list/version/payload/next_run读回 | YAML或run succeeded |
| 飞书动作 | 真实工具结果及所需独立读取/可见呈现 | 模型声称发送/创建 |
| 运行时 | 当前controller版本、依赖和逐App/Profile readiness | PID存在或单一healthz |

有历史纠正时选同一失败模式回归：从目标App/频道的授权只读历史检索失败、用户重复请求、纠正，以及“声称成功却无工具结果”的记录；默认用隔离会话、fixture或rollback dry-run，真实发送/改计划另遵授权。修事实后追查派生报告/缓存污染，不能只修源文件。

结论写Green（已阻断同一模式）、Partial（静态通过但缺真实边界）或Red（仍复现）及缺口。隔离验收使用临时Session，不擅自清空真实频道，不为加载测试破坏R22原Thread续接。记录结果并把重复根因合并回本手册的对应章节。
