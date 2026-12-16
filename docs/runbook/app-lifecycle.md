# App 生命周期与连续重启

Linux生成的systemd user unit对异常退出使用`Restart=on-failure`、`RestartSec=10s`，开机数据库稍晚就绪时会自动重试。主动stop不会自动拉起；controller人工start仍遵守startup预算，超时主动清理并报错，不伪装ready。延迟重启helper显式保留调用者PATH，使用户安装的Node/npx/uvx路径在独立user unit中继续可用，不导出凭据或source env。固定Runtime的路径/hash应保持一致，升级全局CLI后须按引擎指南重新验证，不能只启动Receiver就认定模型可用。

本机可信维护Agent使用`.runtime/anybot`，从项目根执行；其他目录调用时给绝对`--config`和`--env-file`。普通飞书业务工具不包含全局服务管理权限。JSON隐藏Secret；原始配置、env与数据库备份留私有目录。

```bash
.runtime/anybot app list
.runtime/anybot app show --app child-assistant
.runtime/anybot profile list
.runtime/anybot profile check --name codex-glm
.runtime/anybot model list
.runtime/anybot app update --app child-assistant --profile codex-glm --mode work --trigger all
```

Profile／模型定义沿现有YAML。`check`只做配置校验，明确`runtime_verified=false`；模型可填写不等于真实账号／整条路线已验收。已管理App的DB alias优先于`app_profiles`，后续切换用CLI；未管理App继续兼容原YAML。Profile指纹仍由具体定义生成，旧Session／计划快照不热改。

登记前先在飞书开放平台创建App、启用Bot和事件／权限，把Bot加到需要的群。Key须已存在于指定env变量，不传明文参数：

```bash
.runtime/anybot app create --name project-bot --feishu-app-id cli_example --secret-env PROJECT_FEISHU_SECRET --workspace /path/to/project --profile codex-glm
.runtime/anybot app update --app project-bot --new-name another-name --enabled=false
.runtime/anybot app enable --app another-name
.runtime/anybot app disable --app another-name
.runtime/anybot app archive --app another-name
.runtime/anybot app restore --app another-name
```

缺省work/all/disabled。update仅修改显式字段，bool用`--enabled=false`。create预留ID，变更保存pending；list/show显示active、pending、version、applied_version和restart_required。仅Profile的pending可用`config reload`热激活，其余正常启动在接收／调度前激活。已有Run不改；Workspace/有效Profile变化沿现有频道Ensure在下一批关闭旧绑定并新建，其他频道无输入不重写。群独立配置及继承见[群配置手册](channel-profile.md)。改输出／触发不强制换NativeID；`app group-mode`保留为pending变更兼容入口。

delete等价archive，不物理删除历史。归档平台ID永久保留，复用同一个App须restore。仅从archived恢复时默认disabled；重复restore已恢复且启用的App不会停用它。全部App disabled／archived时启动为`admin_idle`：DB/admin ready、零Receiver、FeishuReady=false、业务关闭。重新enable并启动后连接恢复。

服务内任务要求重启时，维护Agent先取得**当前真实Run ID**，在其执行完成前安排：

```bash
.runtime/anybot service restart --after 1m --after-run RUN_ID
.runtime/anybot service restart-status --id TICKET_ID
.runtime/anybot service restart-cancel --id TICKET_ID
.runtime/anybot service status
```

绑定请求先waiting_reply，宿主在成功最终回复附确定性通知后waiting_delivery，实际delivery=sent后才开始约1分钟倒计时。无通知／失败／unknown／无回复终态取消执行并释放活动槽，不修改模型执行结果。独立systemd user unit等待，脱离服务cgroup；到期有任务、队列或在途受理则waiting_idle顺延。空闲检查与暂停受理原子完成，未受理事件走SDK失败ACK／平台重投，再调用现有controller正常restart；新PID ready才succeeded。

独立终端维护可省略`--after-run`，从CLI安排时开始倒计时；该模式不声称飞书用户已收到通知。只允许一个活动请求。执行前可取消；executing后取消返回非零。服务被外部替换、启动失败或绑定回复不明时请求失败可查，不重放原任务。`service start|stop`复用controller，stop立即停服；Agent计划重启使用上述延时入口。并不承诺平台长期不可用时零丢失。

```bash
.runtime/anybot config timeouts show
.runtime/anybot config timeouts set --run 5h --model-request 5h
```

配置重启生效，`service status`／`/status`显示当前有效timeouts。run缺省5h，覆盖互动／计划Prompt／Script与ScriptExecutor，包括原生Codex任务。model_request缺省5h：Claude API_TIMEOUT_MS、AGY自有relay连接／读取、Codex自定义API Key provider的stream_idle_timeout_ms；Codex此项为流空闲预算。固定Codex0.166.0禁止覆盖内置openai Provider，原生路线内部流空闲仍由CLI控制，CLI show明确标注；不把它声称已设5h。外部Provider／FC另有限额，不被本机配置抬高。

其他预算在YAML的timeouts段设置：startup30s、connect20s、native_request30s、send30s、stop30s、shutdown1m、idle30m。stop／shutdown不得超过1m且stop≤shutdown；controller强停预算65s，startup≤2m。保留原持久ANYBOT_TOOL_RESULT_KEY，不source或重写env。5h通过deadline接线和短预算实际停止验证，未宣称5小时浸泡通过。
