# Any Workspace Bot

把飞书会话连接到你的本机 Workspace，让 Codex、Claude Code 或 Antigravity 在同一套消息、文件、计划与运维流程下工作。

[English](README.en.md) · [安装指南](docs/installation.md) · [飞书配置](docs/feishu.md) · [引擎配置](docs/engines.md) · [文档索引](docs/README.md)

## 能做什么

- **多个机器人与工作区**：每个飞书 App 绑定一个目录；单聊、群聊分别保持会话，群可独立选择模型 Profile。
- **持续对话与进度**：流式更新、中间结果、长回复分段、取消与新建会话；执行结果和飞书投递状态分别记录。
- **文件与图片**：下载、保存、混合文本/多图/文件输入。图片不适合原生传入时保留为文件，让 Agent 继续处理。
- **飞书工具**：消息、上传、文档读写/结构编辑/评论等28项工具，加上3项计划和3项只读历史工具。
- **计划与运维**：独立 Prompt 计划、可选 Script 计划、配置/模型/Profile CLI、热加载与回复送达后延时重启。任务预算默认5小时。
- **多引擎**：Codex App Server、Claude Agent SDK、Antigravity SDK/原生ACP；支持原生登录和已验证的第三方API适配路线。
- **可选语音输出**：百度TTS和ffmpeg；不包含原生语音输入、视频理解、统一Goal或Langfuse。

这是面向**可信用户的单机工具**。Agent能够以服务OS用户的权限执行终端命令、访问目录和联网；Workspace是工作目录，不是隔离沙箱。建议使用独立普通用户运行，只把机器人加入可信会话。详见[安全边界](SECURITY.md)。

## 支持情况

| 路线 | 状态 |
|---|---|
| Linux本机 + MySQL8 + Codex原生登录 | 主要运行与验证路线 |
| Codex / Claude / Antigravity + GLM、DeepSeek API | 适配器与真实消息流程已验证；接口约定见引擎指南 |
| Antigravity原生Google登录 | 固定CLI的ACP/MCP路线已验证 |
| Claude原生会员登录 | 接线已实现，真实会员账号验收尚未完成 |
| macOS launchd | 有controller与结构/命令测试，尚无实机验收 |
| Windows | 暂无原生controller；可评估WSL2 Linux环境，未作兼容承诺 |

三种引擎按需安装。首次使用建议先走Codex原生路线，不需要先配置API转发服务。Runtime版本与模型ID是两回事：版本按[兼容表](docs/engines.md)固定，模型选你账号实际可用的ID。

## Quickstart

前提：Linux、Git、Go1.23+、Python3.10+、Node.js22+，以及Docker Engine/Compose2.30+（或已有MySQL8）。[空白机器逐步安装](docs/installation.md)包含依赖准备和已有数据库方式。

```bash
git clone https://github.com/kid0317/any-workspace-bot.git
cd any-workspace-bot
npm install -g @openai/codex@0.166.0
codex login
```

在Codex交互界面的`/model`中确认可用模型ID，再初始化。下面的`MODEL_ID`须替换为该ID，不是Profile名称。

```bash
python3 scripts/setup.py --codex-model MODEL_ID
docker compose -f deploy/mysql.compose.yaml up -d --wait
./bot_controller.sh build
.runtime/anybot db migrate
python3 scripts/install_reply_skill.py
python3 scripts/install_channel_profile_skill.py
./bot_controller.sh start
./bot_controller.sh doctor
```

初始化默认是**db-only**：验证数据库与程序能启动，不接飞书、不调用模型。没有Codex/账号时可省略`--codex-model`，先完成这一步。生成文件在`.private/dev/`；`env`按字面读取，**不要source**，也不要重新生成密钥覆盖已有安装。

接着按[飞书指南](docs/feishu.md)创建自建应用、开启机器人和长连接消息事件，将App Secret写入私有`env`的`FEISHU_APP_SECRET`变量。注册App时只引用变量名：

```bash
mkdir -p "$HOME/workspaces/my-agent"
.runtime/anybot app create --name my-agent \
  --feishu-app-id YOUR_APP_ID --secret-env FEISHU_APP_SECRET \
  --workspace "$HOME/workspaces/my-agent" --profile codex-native \
  --trigger mention_only --enabled
```

编辑`.private/dev/config.yaml`，将`runtime.mode`从`db-only`改成`chat`，再执行：

```bash
./bot_controller.sh restart
./bot_controller.sh doctor
```

在飞书单聊发送“你好”，或在群中精确`@机器人`。`doctor`应显示`ready=true`且Receiver数量匹配；再用真实消息确认模型调用和回复。`profile check`只校验配置，不证明账号或模型可用。

首条回复需要飞书权限、可用模型账号和网络；仓库不附带密钥、会员、转发服务或他人的Workspace。安装失败先看[排障与日常操作](docs/operations.md)，不要对同一App同时开两个Receiver。

## 日常管理

```bash
./bot_controller.sh status
./bot_controller.sh logs
.runtime/anybot app list
.runtime/anybot profile list
.runtime/anybot config timeouts show
.runtime/anybot --help
```

飞书中支持`/help`、`/status`、`/new`、`/stop`、`/cancel`等命令。具体控制语义见[操作指南](docs/operations.md)；群Profile、计划快照、文件保留和语音设置见[文档索引](docs/README.md)。

## 架构与开发

```mermaid
flowchart LR
  F[飞书长连接] --> G[Go消息与队列]
  G --> W[Workspace / 会话 / 计划]
  W --> E[Engine Gateway]
  E --> C[Codex App Server]
  E --> A[Claude SDK Runner]
  E --> B[Antigravity SDK / ACP]
  G <--> D[(MySQL)]
  E <--> T[绑定当前Run的飞书/计划/历史工具]
```

单Go产品服务，Python只作为部分引擎薄Runner；不要求Redis、业务Web框架或云平台。详见[架构](docs/architecture.md)。

```bash
go build ./...
go vet ./...
go test ./... -race -count=1
python3 -m unittest discover -s runners -p 'test_*.py'
python3 -m unittest discover -s scripts -p 'test_*.py'
bash scripts/test_bot_controller.sh
```

贡献和验证方式见[CONTRIBUTING](CONTRIBUTING.md)。问题报告请去掉配置、日志和消息中的个人内容及密钥。项目使用的第三方CLI/SDK及模型服务有各自的许可证和使用条款，不随本项目授权转让账号或服务权利。

## 许可证

[MIT](LICENSE)。第三方依赖、CLI/SDK和模型服务遵循各自条款。历史运维资料、原始验收数据和个人配置保留在维护者本机，不属于公开源代码。
