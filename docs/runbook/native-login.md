# 原生登录环境

版本、依赖和完整Profile入口见[引擎指南](../engines.md)。Bot引用操作者已有的官方CLI登录环境，不执行登录/退出、不把Token装进另一Runtime，不自动回退到API Key或其他模型。

| 字段 | Codex | Claude | Antigravity |
|---|---|---|---|
| engine | codex | claude | antigravity |
| provider | openai | anthropic | google |
| api_protocol | responses | messages | acp |
| connection_mode | native_login | native_login | native_login |
| auth_mode | local_login | local_login | local_login |
| auth_state_dir | 已登录CODEX_HOME | 已登录CLAUDE_CONFIG_DIR | 官方CLI实际应用数据目录 |
| model | 账号可用的明确ID | 账号可用的明确ID | ACP实际广告身份 |

原生Profile不填写endpoint/credential_ref；保留自己的state_root、credential_version、工具目录、固定Runtime版本/路径/hash。Claude/AGY还需要python_executable和runner_path，AGY使用agent_behavior=autonomous。不能从另一机器复制Profile中的绝对路径/hash并宣称可用。

Codex固定CLI0.166.0，account/read须为ChatGPT登录；通常认证根是`~/.codex`。原NativeThread保存在该根，Bot只使用自己的绑定ID。API模式则使用独立状态根，不能把它当原生登录目录。

Claude固定SDK0.2.193/bundled CLI2.1.346，引用自己的CLAUDE_CONFIG_DIR，API模式的密钥环境被明确隔离。原生会员接线尚未完成真实账号验收；不要借API成功宣称会员可用。

AGY固定CLI1.5.31：`auth_state_dir`的父目录作为`--gemini_dir`，basename作为`--app_data_dir`。CLI在SSH与服务精简环境下可能选择不同的token存储；Backend仅在原目录已有`antigravity-oauth-token-unified-session`时为该子进程设`AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1`，只查存在性，不读/复制Token。否则保留原OS存储选择。沿用同一OS用户及keychain上下文，桌面App登录不一定等于CLI登录。

型号必须在当前CLI广告中存在；AGY根据configOptions/models设置并回读，不接受广告之外的名字。思考值也按Engine/型号校验，不把帮助中出现的所有级别当当前型号支持。

## 验证与恢复

先`profile check`核配置，再`doctor`核实际Runtime和唯一Receiver，最后用隔离会话验证模型回答、同Native续聊、工具及回复GET。CLI登录成功或`--version`并不证明完整Bot链路。

保持已有认证文件和持久ANYBOT_TOOL_RESULT_KEY。恢复绑定用App/群CLI与正常controller，不为测试执行/new清真实历史，不复制/删除登录根来解决普通错误。配置改变后旧会话会归档，语义见[群配置](channel-profile.md)。
