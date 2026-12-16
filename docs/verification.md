# 验证范围

证据按边界分别记录；本机曾跑通的真实账号不随仓库分发，不能作为新用户机器已验收的证明。

| 边界 | 可重复验证方式 | 不代表什么 |
|---|---|---|
| 默认单元测试 | Go race、Python、controller fake/解析 | 不调用付费模型或飞书 |
| 新安装 | 独立空MySQL、setup→migrate两次→db-only、CLI与不覆盖检查 | 不证明新账号已登录或首条飞书成功 |
| 引擎 | 固定版本/路径/hash、真实模型调用、原Native续接、工具结果 | CLI --version或配置check不够 |
| 飞书 | 专用App真实Receiver→Engine→回复，再独立GET | HTTP健康、DB succeeded或发送API返回不够 |
| 迁移 | 原数据摘要、全部冻结Native同ID恢复、旧上下文真实续聊、去重/备份与启动gate | 隔离fixture不等于接管真实部署 |
| macOS | 结构/launchd命令测试与Darwin构建 | 尚未实机验收 |

公开树保留synthetic测试和通用安装检查；含真实App/群/原始回复、个人Workspace路径或部署清单的历史材料保存在维护者私有档案，不直接上传。

## 无外部账号的检查

```bash
go build ./...
go vet ./...
go test ./... -race -count=1
python3 -m unittest discover -s runners -p 'test_*.py'
python3 -m unittest discover -s scripts -p 'test_*.py'
bash scripts/test_bot_controller.sh
python3 scripts/check_public_tree.py
```

若启动MySQL集成测试，必须给**独立测试库**和测试配置，先读对应测试的opt-in变量与清理逻辑。不可复用已有运行库。原生模型/外部写入测试另需明确账号、目标会话、输入与readback，勿在公共CI默认调用。

本项目已执行过Codex/Claude/AGY的选定API路线及Codex/AGY原生真实消息验证；Claude原生会员仍缺真实账号，不把旧Story或本机登录态继承成全新用户验收。

## 安装检查结果（2026-12-16）

在Linux amd64容器中验证了独立公开源码副本、空HOME与新MySQL8.4。Go1.23.0、Python3.11、Node和固定Codex CLI作为预装依赖，未挂载维护者的配置或登录态。

- `setup --codex-model fixture-model`生成私有配置；首次controller build从空Go模块缓存下载依赖并成功构建。
- 新库迁移连续执行两次成功；前台db-only返回ready，Receiver为0，真实引擎执行关闭。
- CLI创建/查询停用的合成App；`--profile-only`读取固定CLI版本并导出Profile；没有登录或真实模型请求。
- 重复setup拒绝覆盖，原凭据字节保持不变。
- 系统库拒绝；旧迁移账本、无关表、错误checksum和“合法账本＋其他产品表”分别拒绝。拒绝前后各测试库的schema/data dump完全一致。
- Go build/vet/race、Python runner24项（跳过1项外部依赖检查）、setup2项、controller28项及公开树链接/明显凭据格式检查通过。

此结果证明无外部账号的新安装基础链。它没有执行全新OS依赖安装、真实systemd用户会话、新账号登录、付费模型调用、新飞书App首条消息、macOS或Windows验收。原始安装日志和测试凭据保存在维护者私有档案，不分发。
