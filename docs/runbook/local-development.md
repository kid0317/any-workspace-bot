# 本机开发

新环境从[安装指南](../installation.md)开始。开发者使用独立配置、独立空MySQL和合成App，不复用既有服务。默认`.private/dev`是路径惯例，不保证该目录一定是开发库；执行前读取真实database.name、mode、App列表和controller PID。

```bash
go build ./...
go vet ./...
go test ./... -race -count=1
python3 -m unittest discover -s runners -p 'test_*.py'
python3 -m unittest discover -s scripts -p 'test_*.py'
bash scripts/test_bot_controller.sh
```

默认Go/Python检查使用synthetic/fake/loopback，不调用模型和飞书。MySQL测试按各测试声明的opt-in配置独立测试库；不得把现有业务库指给集成测试。具体见[验证范围](../verification.md)。

controller的build会发布新的本机binary generation，start/stop/restart操作当前checkout的user unit；不能在生产checkout把这些命令当无副作用测试。运行验证应在隔离checkout/容器完成，真实App的Receiver唯一性必须保持。

配置/env不source，已有加密key不覆盖。env同名进程变量优先，注意systemd环境与终端差异。模式包括db-only、observe和chat，详见[配置](../configuration.md)和[运维](../operations.md)。

代码、配置、schema和当前新输入分别取证。模型调用、飞书发送/GET、原Native续聊、容器和Mac实机是不同边界，不能用一个通过代替其他验收。
