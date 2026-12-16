# 从空白机器安装

主路线为Linux本机服务，MySQL可以原生安装或单独用Docker运行。无需先安装Claude/Antigravity、Redis、云平台或API转发服务。

## 1. 系统与依赖

使用独立普通用户，准备可访问GitHub、Go模块源、npm和所选模型服务的网络。以下命令以Ubuntu/Debian为例：

```bash
sudo apt-get update
sudo apt-get install -y git curl ca-certificates python3 python3-venv build-essential
```

再按官方指南安装[Go1.23或更新版本](https://go.dev/doc/install)、[Node.js22或更新版本](https://nodejs.org/en/download)和[Docker Engine](https://docs.docker.com/engine/install/)及[Compose插件](https://docs.docker.com/compose/install/linux/)。发行版默认Go可能较旧，以实际版本为准。

```bash
go version
python3 --version
node --version
docker version
docker compose version
```

数据库Compose使用`env_file.format: raw`，需要Compose2.30+。已有MySQL8时不用Docker。Codex路线不需要Python第三方库；Claude/Antigravity依赖按[引擎指南](engines.md)另装。

## 2. 下载源码与初始化

```bash
git clone https://github.com/kid0317/any-workspace-bot.git
cd any-workspace-bot
```

最小安装（不需要模型账号）：

```bash
python3 scripts/setup.py
```

若准备直接接Codex，先安装固定CLI、登录并从其`/model`界面取得你可用的模型ID；再在尚未初始化的目录执行：

```bash
npm install -g @openai/codex@0.166.0
codex login
python3 scripts/setup.py --codex-model MODEL_ID
```

两种初始化方式二选一。脚本拒绝覆盖已有安装，不会旋转旧密钥，也不会替你登录或更改全局Provider设置。生成文件采用JSON格式（合法YAML子集）：

| 文件 | 用途 |
|---|---|
| `.private/dev/config.yaml` | 程序配置，初始db-only；名称沿用历史惯例 |
| `.private/dev/env` | 字面凭据；持久`ANYBOT_TOOL_RESULT_KEY`用于工具结果/资源加密 |
| `.private/dev/mysql.env` | 新MySQL容器初始化使用的独立数据库用户与随机密码 |

目录0700、文件0600；不source、不提交这些文件。已有MySQL可先在当前shell设置`ANYBOT_DB_PASSWORD`为专用用户密码，再运行setup；脚本只读取该值，不输出它。不要用root账号运行Bot数据库连接。

自定义端口和库名示例：

```bash
python3 scripts/setup.py --database my_bot --db-user my_bot \
  --db-port 13306 --listen 127.0.0.1:18880
ANYBOT_MYSQL_PORT=13306 docker compose -f deploy/mysql.compose.yaml up -d --wait
```

只有`config.yaml/env`路径改变时，才需要为后续所有CLI/controller命令统一设置`ANYBOT_CONFIG`、`ANYBOT_ENV_FILE`或全局`--config/--env-file`参数。Compose样例固定读取`.private/dev/mysql.env`，自定义`--directory`时也需调整该挂载路径。

## 3. 启动数据库

没有MySQL时：

```bash
docker compose -f deploy/mysql.compose.yaml up -d --wait
```

仅发布host loopback，数据放在Compose命名volume；再次up不会重新设置已有volume的密码。不要随意执行`down -v`，它会删除数据库。

已有MySQL8时，用管理员工具创建**独立空库**及仅有该库权限的专用用户，再用其连接信息初始化：

```sql
CREATE DATABASE any_workspace_bot CHARACTER SET utf8mb4;
CREATE USER 'anybot'@'localhost' IDENTIFIED BY 'REPLACE_WITH_YOUR_OWN_PASSWORD';
GRANT ALL PRIVILEGES ON any_workspace_bot.* TO 'anybot'@'localhost';
```

账号host部分要与实际连接来源匹配；远程数据库不要照抄localhost。普通安装允许空库或有可核验Anybot迁移账本的库；系统库、旧Codex库及其他产品库会被拒绝，不能用新安装步骤代替[旧部署迁移](sop/offline-migration.md)。

## 4. 构建与数据库自检

```bash
./bot_controller.sh build
.runtime/anybot db migrate
.runtime/anybot db migrate
./bot_controller.sh start
./bot_controller.sh doctor
```

第二次migrate应保持幂等。初始`mode=db-only`，没有Receiver，不调用模型。Linux controller需要可用的systemd user manager：`systemctl --user status`应能工作。仅对已安装依赖的新机器测试时，也可前台运行，不依赖systemd：

```bash
.runtime/anybot-server --config .private/dev/config.yaml --env-file .private/dev/env
```

在另一个终端执行`curl -fsS http://127.0.0.1:18080/status`，检查`ready=true`、`scope=database_only`。Ctrl+C正常停止；前台实例与controller不要同时运行。

## 5. 接入飞书与模型

按照[飞书配置](feishu.md)准备App Secret、Bot和长连接事件，再按[README Quickstart](../README.md#quickstart)注册App、切`chat`并重启。只有设置了`--codex-model`才会生成`codex-native`；若先做了最小安装，先切`chat`并重启至`admin_idle`（尚无启用App，Receiver为0），再按[引擎指南](engines.md)在线添加Profile。db-only仅供数据库自检，不提供模型/Profile管理接口；无需删除现有配置或重新生成key。

首次验收：真实单聊/精确@消息应获得模型回复；连续两轮记忆相同，`/status`显示实际Profile/Run/投递状态。图片/文件、文档和语音还需要对应飞书权限及依赖，不因基础安装ready就宣称全部外部功能可用。

## 6. 长期运行与升级

```bash
systemctl --user enable any-workspace-bot-dev.service
./bot_controller.sh status
./bot_controller.sh logs
```

unit名称保留`dev`历史后缀，不决定数据库或运行模式。需要无登录用户会话时由管理员配置user linger。升级、备份、延时重启及恢复见[运维](operations.md)。macOS见[可选部署](runbook/native-deployment.md)；当前没有Windows原生安装器。
