# Provider、模型与Profile CLI管理

管理同一份主YAML中的`provider_connections`、`model_catalog`和`engine_profiles`。群选择继续使用[channel profile](channel-profile.md)，App绑定使用[app CLI](app-lifecycle.md)。不直接改数据库、不会重写旧Run/Session/计划快照。

## 命令

全局`--config`/`--env-file`放在命令前；默认本机开发配置。三类对象使用同一组命令：

```bash
.runtime/anybot provider list
.runtime/anybot provider show --name my-connection
.runtime/anybot provider check --name my-connection
.runtime/anybot model check
.runtime/anybot profile show --name codex-glm
.runtime/anybot provider create --name my-connection --file connection.yaml
.runtime/anybot model create --name example/model --file model.yaml
.runtime/anybot profile create --name project-low --from codex-glm --file profile-patch.yaml
.runtime/anybot provider update --name my-connection --file connection-patch.yaml
.runtime/anybot model update --name example/model --file model-patch.yaml
.runtime/anybot profile update --name project-low --file profile-patch.yaml
.runtime/anybot profile set --name project-low --effort medium
.runtime/anybot profile delete --name project-low
.runtime/anybot model delete --name example/model
.runtime/anybot provider delete --name my-connection
```

create可从同类已有定义克隆；update不接受`--from`，只做顶层字段patch，未指定字段保留。嵌套对象（如image_routes）整项替换；空字符串/null可清空可选字段，但最终候选仍须有效。create重复名和update/delete缺失名明确失败，不静默upsert。JSON也是合法spec，`--file -`从stdin读取，单份spec最多32KiB；未知字段、重复键、多文档拒绝。

list/show/check可离线读取和严格校验当前文件；不调用模型，`runtime_verified=false`不证明账号/远端可用。profile list保持alias列表，show除旧摘要字段外给完整`definition`（snake_case配置字段）和已解析`effective`快照（Runtime字段）。不能把effective复制回声明；ID/InputPolicy为派生字段不接受写入。

create/update/delete及旧profile set要求本机服务在线，统一经已有认证控制面校验、保存并热发布；离线明确失败，不先改文件再报告reload失败。服务不可用时先启动/修复服务，可稍等约2分钟再查询，不盲重放结果未知的create。CLI或Agent不用手改主YAML。

## Provider引用与完整参数

API连接spec示例，仅有凭据引用：

```yaml
provider: example
endpoint: https://example.invalid
api_protocol: responses
connection_mode: fc_responses
credential_ref: EXAMPLE_API_KEY
credential_version: v1
auth_mode: api_key
```

可用协议沿现有三Engine：Codex responses/fc_responses、Claude messages/fc_messages、AGY chat/local_openai_fc_tool_choice_auto。native_login沿既有原生Provider/protocol和绝对auth_state_dir，不填API endpoint或credential_ref，见[native-login](native-login.md)。凭据值在既有env/OS登录环境配置，本CLI不接收Key、不回显值、不复制登录态；更新引用/密钥版本用provider update。配置有效不等于新Provider协议或新型号已通过真实验收。

引用型Profile patch：

```yaml
provider_ref: my-connection
model: model
reasoning_effort: low
tool_catalog: feishu28-schedule3-history3-v1
```

非连接参数仍在Profile：engine、model、runtime_executable/runtime_version/runtime_sha256、SDK/Python/runner、state_root、permission_policy、memory_policy、skills_path、agent_behavior和reasoning_effort/tool_catalog。新建完整Profile可通过spec提供所有现有参数；通常克隆本机已验证路线后改所需字段最直接。Runtime/协议/effort按现有校验，不接收未实现参数。原始终端/网络许可取舍见[完整执行](full-execution.md)。

provider_ref是可选的；现有内联Provider字段无需迁移。provider list只列显式声明的命名连接，不自动从旧Profile生成新定义；旧连接可由profile show/update管理，也可先创建命名连接再用profile update设置provider_ref。引用Profile的连接字段由该连接提供；更新/克隆时显式设置非空provider_ref会先清除旧内联连接字段，再应用patch。手写配置若混入冲突值则拒绝，不暗自选择优先级。清除provider_ref转回内联时须同时补齐连接字段。冻结快照只保留已解析连接，不保留可变引用；等价内联与引用产生相同指纹，连接版本/其他有效参数变化才换新会话。

## 模型目录

模型键为真实provider/model，与连接alias分开。例：

```yaml
inputs: [text]
file_access: local_tools
image_routes: {}
```

支持声明text/image/audio/video；当前产品编码能力仍以既有模态实现为准，声明不会新增语音/视频输入。图片只有当前Engine/连接方式、Runtime/SDK版本匹配且image_routes状态verified才原生传图；不能处理时仍按文件保留，不由框架拒绝或自动换模型。未使用条目的输入、文件方式和路线也严格校验，不自动升级verified。

## 引用保护、生效与恢复

Provider仍被Profile引用、model仍被Profile或群模型覆盖使用、Profile仍被YAML App/DB App（含disabled/pending）或群使用时，删除失败；先用show/list及App/群CLI解除引用，再按Profile→model/provider顺序删除。错误报告引用类型或候选校验原因，不回显提交spec中的凭据字面值。旧计划/历史已冻结完整快照，单独存在历史快照不阻止删除目录条目；不会改写或重路由它们。

候选统一校验所有定义、active/pending App与群/Runtime；失败不写文件、不发布。成功按原权限同目录rename保存并更新现有内存配置，结果带saved/reloaded和next_batch说明；CRUD不激活无关App pending。混合pending按原规则先重启处理，App Profile-only pending仍用显式config reload激活。

当前Run按原快照完成，排队下一批重新解析；Profile变化归档旧会话并新建，旧历史保留。无跨文件/DB的全局事务、Watcher、自动切路或补偿器。操作结果不明先show/check/群show查询；需要恢复定义时用原spec更新，群回App默认用inherit，保持原env/Key和登录态。
