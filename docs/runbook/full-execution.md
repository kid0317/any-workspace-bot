# 完整本机执行与思考强度

本项目面向可信操作者的个人部署，local-full-v1策略允许终端命令、Workspace外文件读写和联网。安装者须理解[安全边界](../../SECURITY.md)：App接收的请求可能驱动服务OS用户执行操作。旧workspace-basic-v1仅作为历史标签兼容，不再执行canary白名单。CWD按App路由，不表示文件访问边界；本机执行不提升OS身份。

API-Key与本机登录路线均继承真实用户HOME，`~`、Git和SSH文件按本机正常位置查找；不再重定向空的Session home。CLAUDE_CONFIG_DIR及SDK app_data_dir/save_dir仍显式绑定Profile认证/状态，不复制全局凭据、不继承全部进程环境。旧私有home目录保留，不迁移或删除；不据此宣称已验证所有SSH agent认证方式。

| 引擎 | 当前运行方式 |
|---|---|
| Codex | danger-full-access、never；live Web Search、原生multi-agent；其余原生工具保留Runtime默认可用项 |
| Claude | 完整claude_code工具preset；sandbox.enabled=false；所有许可回调直接Allow。固定CLI拒绝root使用bypassPermissions，因此不使用该模式，不伪装身份 |
| Antigravity SDK | allow_all关闭Workspace containment；终端sandbox关闭；完整工具集合仅排除自主模式不可用的ask_question；子Agent开启 |
| Antigravity ACP | 官方dangerously-skip-permissions；当前Session的工具许可直接允许。账号准备与版本边界见[native-login](native-login.md) |

宿主不追加命令/路径白名单，也不覆盖项目业务指令或擅改用户已有原生设置。Claude原生加载的项目显式deny/Hook仍可能影响工具，错误应按实际来源排查；用户当前规则始终有效。搜索/图片生成等工具曝光不等于当前Provider提供远端服务；不可用如实失败，不换模型、不伪造结果。业务工具仍绑定App/频道/Run，飞书文档的preview/apply及实际权限合同继续有效。

## 思考强度

```bash
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env profile show --name codex-glm
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env profile set --name codex-glm --effort high
# 空值恢复原生默认
.runtime/anybot --config .private/dev/config.yaml --env-file .private/dev/env profile set --name codex-glm --effort ''
# profile set统一在线校验/保存/热发布；服务不在线时不写文件，先恢复服务再请求
.runtime/anybot config reload
```

群级思考配置可用[channel profile CLI/Skill](channel-profile.md)，无需改App默认。非Agent配置确需重启时，服务内任务仍按[连续重启](app-lifecycle.md)绑定当前Run、回复送达后延时。

Provider/模型/完整Profile定义的创建、更新、查询与删除见[配置管理CLI](config-management.md)；沿用已实现的参数和校验，不通过CLI声明未实现的原生工具/远端能力。

| 路线 | Profile reasoning_effort |
|---|---|
| Codex | none/minimal/low/medium/high/xhigh → turn/start.effort |
| Claude | low/medium/high/xhigh/max → SDK effort；具体型号对级别的接受程度由原生Runtime/Provider决定 |
| Google自定义OpenAI SDK | 固定SDK无公开传输入口；非空配置明确报错，不能填值后静默忽略 |
| Google原生ACP | low/medium/high/xhigh或空值；固定1.5.31当前型号实际广告这四级，选择后匹配thought_level并回读；none/max在保存前拒绝 |

该字段进入现有Profile摘要与Session/Run/计划快照。修改并热加载后，下一批互动按现有规则新建Session，保留旧历史；当前Run和旧计划仍用原思考快照。空值不改变既有摘要。profile CLI只更新指定alias字段，不改env/登录态；群覆盖见独立手册。

账户额度查询已删除，不是待开发；/status保留当前会话、队列、终态、投递、实际token及思考配置，费用未知不估算。日常六个Profile保留34业务工具，Codex/Claude默认high。Claude会员账号按既有用户裁决延期；原生Google CLI与Bot ACP分别记证据，不互相代替。
