# 单机服务生命周期与业务模式

`cmd/server` 的主 goroutine 顺序调用 `Start(ctx)` → `Wait(ctx)` → `Stop(shutdownCtx)`。信号只取消运行 context；Start 返回后才清理，包括启动失败。接口保持不变，不支持任意并发 Start/Stop 协议。

Service 持有成功构造的 Receiver，包括 Connect 失败的对象。Start 返回失败时不另起清理流程；调用方始终执行一次 Stop。Stop 先撤销 ready，再按创建反序关闭 Receiver，chat 模式随后停止／drain Worker，最后 Store.Close；使用同一个调用方退出 context。未提供 deadline 的简单调用才使用 Settings.ShutdownTimeout 作为共同预算。顺序重复 Stop 返回第一次结果。

HTTP/Snapshot 与 SDK 回调仍然并发，必要状态锁保留，IO 不持有 Service 状态锁。db-only不创建Receiver；observe与chat的空集合不能作为飞书ready，断线、DB或日志故障会撤销ready。observe仅计数、不解析或处理业务，正观察窗口只适用于observe。

chat在连接前通过PrepareChat校验MockReady、收口重启遗留状态、初始化逐App API和Bot身份，再向Receiver注入Worker.Accept。Snapshot区分business_processing_enabled、engine_kind=mock与real_engine_execution_enabled=false，不能把业务Mock称为observe，也不能当真实引擎。具体组装在cmd/server；不新增业务Web服务。

已删除 startup cancel/done、late-factory 资源转交、并行 cleanup 结果通道及等待任意同时启停的逻辑。依赖应遵守 ctx；不以多层 goroutine 保证无视 context 的永远挂起依赖也能回收，真实进程最终由独立 unit 停止超时兜底。
