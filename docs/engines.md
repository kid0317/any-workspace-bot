# 引擎、Provider与模型

Profile固定Runtime版本/路径/hash、Provider、模型、认证方式、状态根、工具目录和思考强度；同一个引擎不等于同一个模型。不能只改模型字符串就推定接口兼容。

## 版本与路线

| 路线 | 固定Runtime/SDK | 认证与接口 |
|---|---|---|
| Codex原生 | CLI0.166.0 | 已登录CODEX_HOME、OpenAI原生；主要安装路线 |
| Codex API | CLI0.166.0 | Responses API、自定义Provider env引用 |
| Claude | Python SDK0.2.193 / 其bundled CLI2.1.346 | 原生CLAUDE_CONFIG_DIR，或适配Anthropic Messages的网关 |
| Antigravity API | google-antigravity0.1.24 / 对应localharness | 当前支持指定FC网关的Chat Completions适配 |
| Antigravity原生 | 官方CLI1.5.31 | 既有Google登录，ACP；无需Antigravity Python SDK |

升级CLI/SDK需要重新验证协议和指纹，不应只改版本字符串。原生Codex和AGY已做过真实消息/工具流程，Claude原生会员还缺真实账号验收。API组合的实证限于已测GLM/DeepSeek网关路线，不代表任意OpenAI兼容服务都能直接接。

## Codex原生

安装与登录按[官方CLI文档](https://developers.openai.com/codex/cli/)，本项目固定npm版本：

```bash
npm install -g @openai/codex@0.166.0
codex --version
codex login
```

选择账号`/model`里存在的ID。新安装可直接`scripts/setup.py --codex-model MODEL_ID`。已有最小安装时，先完成db-only数据库自检，再将配置的`runtime.mode`设为`chat`并重启。没有启用App时，服务以`admin_idle`运行、Receiver为0，可在线管理模型与Profile；db-only不提供这些管理接口。然后在仓库根导出不含密钥的Profile：

```bash
python3 scripts/setup.py --profile-only --codex-model MODEL_ID > .private/dev/codex-profile.json
.runtime/anybot model create --name openai/MODEL_ID --file examples/model-local-files.yaml
.runtime/anybot profile create --name codex-native --file .private/dev/codex-profile.json
.runtime/anybot profile check --name codex-native
```

`MODEL_ID`必须在两条命令中一致，若模型定义已经存在则用show/update而不是重复create。导出的路径/hash来自本机，不应复制给另一台机器。原生认证根通常是`~/.codex`，API模式使用独立state_root；本程序不执行登录或把OAuth文件装入另一引擎。

文件默认开启local_tools；图片仍可按文件交Agent处理。只有特定模型/Runtime组合真实验证后才把image_routes设verified，不为“开启图片”伪造验证状态。

## Claude与Antigravity SDK依赖

按需创建独立venv，不覆盖系统Python或其他引擎环境：

```bash
python3 -m venv .private/claude-venv
.private/claude-venv/bin/pip install -r runners/claude/requirements.lock
python3 -m venv .private/antigravity-venv
.private/antigravity-venv/bin/pip install -r runners/antigravity/requirements.lock
```

两者包元数据要求Python3.10+；依赖按各自lock安装。原生AGY可以用系统Python3运行ACP Runner，不需要第二个SDK环境。

使用绝对路径填Profile：Claude runtime位于其venv的`site-packages/claude_agent_sdk/_bundled/claude`，Runner是本仓库`runners/claude/runner.py`；Antigravity API runtime是`site-packages/google/antigravity/bin/localharness`，Runner是`runners/antigravity/runner.py`。用目标venv的Python查包位置并计算SHA256：

```bash
.private/claude-venv/bin/python - <<'PY'
import claude_agent_sdk, hashlib
from pathlib import Path
p=Path(claude_agent_sdk.__file__).parent/'_bundled/claude'
print(p, hashlib.sha256(p.read_bytes()).hexdigest())
PY
```

SDK真实版本用目标Python的`importlib.metadata.version()`读取；runtime_version、sdk_version、runtime_sha256、python_executable、runner_path均是独立字段。完整字段及CLI见[配置管理](runbook/config-management.md)。[Claude SDK官方参考](https://code.claude.com/docs/en/agent-sdk/python)描述SDK选项，不代替本项目固定版本的实测合同。

## API接口约定

- Codex：`api_protocol=responses`、`connection_mode=fc_responses`，endpoint是支持Responses和工具调用的HTTPS base URL，Key只通过credential_ref引用。
- Claude：`api_protocol=messages`、`connection_mode=fc_messages`；当前Runner在endpoint后追加`/apps/anthropic`作为Anthropic base URL。需要提供该网关路径，不可直接填任意供应商的Messages endpoint。
- Antigravity API：`api_protocol=chat`、`connection_mode=local_openai_fc_tool_choice_auto`；当前relay明确限定`.fcapp.run`网关并转到`/compatible-mode/v1/chat/completions`。这不是通用任意host直连适配器。

仓库不提供已部署网关或API Key；想接新供应商要先做真实契约验证。不要通过改URL绕过Runtime/认证校验或静默换模型。

## 原生Claude / Antigravity

Claude使用自己的既有登录环境：`engine=claude`、`provider=anthropic`、`api_protocol=messages`、`connection_mode=native_login`、`auth_mode=local_login`、auth_state_dir指向该账号CLAUDE_CONFIG_DIR；不填endpoint/credential_ref。账号验证目前延期，不能把API通过当作会员通过。

AGY按[官方安装/认证文档](https://antigravity.google/docs/cli)准备固定1.5.31和自己的Google登录。Profile使用`engine=antigravity`、`provider=google`、`api_protocol=acp`、`connection_mode=native_login`、`auth_mode=local_login`、`agent_behavior=autonomous`，auth_state_dir引用真实CLI应用数据目录；model必须在当前账号ACP广告中存在。路径、hash与登录存储要实际核对，不能假定桌面App和CLI共享状态。

原生AGY沿`--gemini_dir AUTH_PARENT --app_data_dir AUTH_BASENAME`使用原环境；仅在该目录已有对应token文件时选择官方文件存储，不读/复制Token、不制造登录态。细节见[原生登录](runbook/native-login.md)。

## Skill与全局配置

各Runtime全局路径不同。Codex原生保持自己的CODEX_HOME发现；其他路线通过项目规则、全局Skill索引及可选Skill view读取原文件。Claude额外目录只有`.claude/skills`即可，不能顺带复制API设置或认证；AGY API使用skills_paths，原生ACP支持显式来源索引。

同名不同内容保留来源，项目和当前Runtime的明确来源优先。插件/MCP设置、原生认证与全局记忆不是可无条件跨引擎复制的文件夹；首次配置后应在隔离Session确认实际Skill发现/使用和工具可用。
