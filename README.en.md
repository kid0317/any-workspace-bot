# Any Workspace Bot

A self-hosted Feishu bot that connects conversations to local workspaces through Codex, Claude Code, or Antigravity.

[中文](README.md) · [Installation](docs/installation.md) · [Feishu setup](docs/feishu.md) · [Engines](docs/engines.md)

Features include per-app workspaces, persistent per-channel sessions, streaming progress, files and images, Feishu document tools, scheduled prompts, optional scripts, read-only history, and CLI lifecycle/configuration management. Optional Baidu TTS provides voice output. Native audio input, video understanding, unified Goals and Langfuse are not implemented.

**Trusted users only:** agents run commands, access files and use the network as the service OS user. A workspace is a working directory, not a sandbox. Run under a dedicated unprivileged account. See [SECURITY](SECURITY.md).

## Quick start

The primary tested platform is Linux with MySQL8. Requirements: Git, Go1.23+, Python3.10+, Node.js22+, and Docker Engine with Compose2.30+ (or an existing MySQL8 server).

```bash
git clone https://github.com/kid0317/any-workspace-bot.git
cd any-workspace-bot
npm install -g @openai/codex@0.166.0
codex login
# Replace MODEL_ID with an ID available in the Codex /model picker.
python3 scripts/setup.py --codex-model MODEL_ID
docker compose -f deploy/mysql.compose.yaml up -d --wait
./bot_controller.sh build
.runtime/anybot db migrate
python3 scripts/install_reply_skill.py
python3 scripts/install_channel_profile_skill.py
./bot_controller.sh start
./bot_controller.sh doctor
```

Setup starts in `db-only` mode: no Feishu receivers or model requests. Omit `--codex-model` to test the database-only installation without Codex. Generated files live under `.private/dev/`; keep them private, never source the literal env file, and preserve the persistent encryption key across restarts.

Create a Feishu self-built app, enable its bot and long-connection message subscription, and add its secret as `FEISHU_APP_SECRET` in the private env file. Then:

```bash
mkdir -p "$HOME/workspaces/my-agent"
.runtime/anybot app create --name my-agent \
  --feishu-app-id YOUR_APP_ID --secret-env FEISHU_APP_SECRET \
  --workspace "$HOME/workspaces/my-agent" --profile codex-native \
  --trigger mention_only --enabled
```

Set `runtime.mode` to `chat` in `.private/dev/config.yaml`, restart the controller, and send a real Feishu message. Use an exact mention in groups. A configuration check alone does not prove that authentication, permissions, or a model request works.

Codex native login and selected third-party API routes have been exercised. Antigravity native ACP is supported at the pinned version. Claude native subscription authentication is wired but has not been validated with a real subscription account. macOS has a launchd controller and structural tests, but no hardware acceptance; native Windows is not supported. See the [engine matrix](docs/engines.md).

## Development

The product is one Go service, MySQL, and optional Python engine runners. No Redis or external business web framework is required.

```bash
go build ./...
go vet ./...
go test ./... -race -count=1
python3 -m unittest discover -s runners -p 'test_*.py'
python3 -m unittest discover -s scripts -p 'test_*.py'
bash scripts/test_bot_controller.sh
```

See [CONTRIBUTING](CONTRIBUTING.md), [architecture](docs/architecture.md), and the [documentation index](docs/README.md). Licensed under [MIT](LICENSE). This repository does not contain model accounts, API keys, production data, or personal workspaces. Third-party CLIs/SDKs and model services retain their own licenses and terms.
