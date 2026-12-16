# 配置

主配置是严格YAML（JSON也接受）；未知字段和多文档会被拒绝。默认路径`.private/dev/config.yaml`与`.private/dev/env`，也可通过CLI全局参数指定。controller使用`ANYBOT_CONFIG`/`ANYBOT_ENV_FILE`，两者要指向同一安装。

`scripts/setup.py`是新安装入口；[config.yaml.template](../config.yaml.template)提供带注释的字段参考，[.env.example](../.env.example)仅含占位符。不要覆盖已有配置来“升级模板”。

| 区域 | 关键字段与作用 |
|---|---|
| server | listen只能是loopback地址和有效端口，默认127.0.0.1:18080 |
| database | 独立库host/port/name/user、password_env；密码来自字面env或进程环境 |
| runtime | db-only / observe / chat；仅observe支持正的observe_for |
| engine_profiles | 固定引擎、Runtime版本/路径/SHA256、模型、认证方式、工具目录与策略 |
| provider_connections | 可选命名连接；Profile可使用provider_ref，避免复制连接字段 |
| model_catalog | provider/model输入声明、local_tools文件能力、按版本验证的原生图片路线 |
| app_profiles | 旧式App名→Profile映射；CLI管理后的DB alias优先 |
| timeouts | run/model_request默认5h；startup≤2m，stop/shutdown≤1m |
| attachments | 单资源/整消息字节、数量和保留时间；初始每项30MB、最多4项、7天 |
| schedule/scripts | 计划配额、tick/misfire；Script计划初始关闭 |
| voice_output | 百度TTS凭据引用、voice、ffmpeg/ffprobe；初始关闭 |

env是字面`KEY=value`，支持可选外层引号，但不会执行shell、变量展开或转义。不要source。进程环境的同名变量优先，包括明确空值；排障时注意终端和systemd实际环境是否不同。

```bash
.runtime/anybot profile list
.runtime/anybot profile show --name codex-native
.runtime/anybot profile check --name codex-native
.runtime/anybot config timeouts show
```

Profile、Provider和模型完整CLI见[配置管理](runbook/config-management.md)。定义变更要求服务在线；本机控制面候选校验成功后保存并热发布。App启停/凭据/Workspace/模式及数据库/监听等变更需要重启。Profile-only pending可`config reload`；旧Run和计划快照不被重写。

模型名字可配置不代表接口真正支持；第三方API须符合对应适配器约定。不存在的模型、协议或认证失败会报错，不自动改模型或回退到其他Provider。引擎设置见[engines](engines.md)。
