# 原生与可选部署入口

默认继续本机单Go产品服务，由`./bot_controller.sh build/start/stop/restart/status/logs/doctor`管理；macOS自动转交launchd原生controller。macOS准备Go、Python3、MySQL及当前使用的固定Runtime，再运行`scripts/macos_native_setup.sh`；已有配置/env/登录根不覆盖。配置本地DB/user，按脚本提示`anybot db migrate`，以db-only启动后沿现有App/Provider/model/Profile CLI初始化，选择chat并重启。日志从配置的应用日志读取，doctor同时核对launchd PID、当前构建与HTTP ready，停止未确认拒绝接着启动。当前没有Mac硬件，结构/隔离命令和Darwin构建不等于真实Mac运行验收。

可选Codex远端Runtime：构建`go build -o .runtime/anybot-bridge ./cmd/anybot-bridge`及`go build -o .runtime/anybot-remote ./cmd/anybot-remote`。在受控本机或SSH私有转发后启动bridge，默认只监听127.0.0.1:7070，固定执行Codex；业务服务与凭据管理仍只有主Go服务。Profile的runtime_executable/hash指向remote二进制，runtime_version仍是远端实际Codex版本，新增`runtime_address: 127.0.0.1:7070`。版本探针实际调用远端`--version`；不把TCP连通当模型成功。请求传递原Codex参数及本次明确的CODEX_HOME/Provider key，不继承其他Provider凭据；两端Workspace/状态目录必须相同绝对路径，路径可通过挂载保持。远端实际停止不明时保留needs_review，用确认恢复CLI核对，不将本机relay退出冒充远端进程清理证明。

`ANYBOT_REMOTE_ADDR=127.0.0.1:7070 .runtime/anybot-remote --health`检查远端Runtime真实版本。连接失败、协议中断或Runtime版本不符仍报错，无隐式回退到本机或其他模型。

容器工件位于`deploy/Dockerfile`与`deploy/compose.yaml`，分别提供bot/bridge可选profile。构建上下文用白名单，私有配置、登录态、日志、消息与附件不进入镜像；运行时显式挂载。bot采用Linux host网络，使本机loopback控制面及MySQL地址不变；Mac Docker Desktop网络设置不由结构检查推定可用。bridge端口仅发布到host loopback。手动使用compose前按原controller停旧Receiver，不能对同一App启动双Receiver。首次安装优先按[安装手册](../installation.md)操作。

bot镜像默认只安装Codex；启用Claude/AGY时分别显式传`--build-arg INSTALL_CLAUDE=true`或`--build-arg INSTALL_ANTIGRAVITY=true`，依赖沿各requirements.lock固定版本，不无条件安装未用Engine。安装配置保留原Profile/Catalog/认证存储引用。容器内Runtime路径需按镜像实际路径填写并固定hash；原生AGY官方CLI与Google登录存储仍由操作者单独准备，不把SDK包安装当原生会员验证。
