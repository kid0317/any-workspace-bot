# 飞书连接、文本入口与发送适配器

公开入口：`NewObserver(domain.App, Options, *slog.Logger) (*Observer, error)`。

- `Options.ConnectTimeout`：等待 SDK 原生 ready 的上限，0 使用 20 秒，负数拒绝。`AutoReconnect` 显式传给 SDK，零值为 false。`OnMessage=nil` 为 S01 纯观察；chat 模式显式注入回调，并通过 `BotOpenID` 指定当前 Bot 的精确身份。
- `Connect(ctx)`：首次调用启动一个 SDK client，等待当前实例 `OnReady`/有效 `OnReconnected`、安全错误或 deadline。参数 context 继续作为连接存活期；返回成功不取消它。构造及 bootstrap 不等于 ready，重复 Connect 拒绝。
- `Snapshot()`：并发安全的 `domain.ReceiverStatus` 副本。`ConnectedAt` 是最近一次原生连接成功时间；是否当前就绪始终依据 `State`。`ObservedEvents` 是收到的 typed 平台事件数，不等于业务受理数。观察模式不读取正文或访问 Workspace。
- `Close(ctx)`：先撤销 ready，再在状态锁外直接调用固定 SDK 的 `CloseAndWait(ctx)`，使用调用方统一退出预算，成功才标 stopped。顺序重复 Close 返回首次结果；失败为静态 `ErrCleanupFailed` / `cleanup_failed`。

SDK 固定为 **v3.14.0**，依赖清单由根项目维护。wrapper 以 SDK `CloseAndWait` 完成、等待 context 未超时确认原生 worker 回收；不输出 SDK run 原始退出错误。没有可选 legacy 接口、Close fallback、独立清理 goroutine 或额外关闭预算。旧版 v3.9.9 失败证据保留在历史记录，不保留其兼容实现。

生命周期由同一调用方顺序执行 Connect → 等待/取消 → Close；context 取消只让 SDK 停止，回收由调用方统一执行。Connect 失败也必须随后 Close。快照与 SDK 回调仍受锁保护，停止后迟到 ready 不复活。依赖应遵守 ctx；不再承诺任意并发 Connect/Close 或无视 ctx 的恶意 fake 可优雅收口，进程卡死由独立 unit 的停止超时兜底。

所有 SDK 和 Dispatcher 后续日志均由 no-op logger 丢弃，只由 Observer 输出固定生命周期字段/安全错误码。SDK 的公开构造函数会在可安装 logger 之前输出唯一固定、无凭据的 `event-dispatch is ready` 初始化行；这是已确认的例外，没有使用全局 stdout 重定向、unsafe 或 SDK 补丁。

只注册 `im.message.receive_v1`。观察模式 handler 只计数并返回 nil；chat 模式由 `Normalize` 校验 App、真实 chat_type/chat_id、message/event/sender 身份及时间，把普通文本或 unsupported 元信息交给业务回调，不替业务做落库、队列或调用引擎。Bot 发送和缺必要身份的事件忽略；文本只去掉与配置 BotOpenID 精确匹配的 mention key，保留其他 @。业务回调失败交给 SDK 返回失败 ACK，成功 ACK 不代表最终回复已经投递。未知事件仍由 SDK 返回 NotFound/ACK 500。同 App 多 WS 仍随机分流，观察实例不是旁路镜像。

`NewAPI(app)` 创建绑定单 App 的 HTTP 适配器，使用 SDK IM v1 的文本／interactive 卡片创建、PATCH 卡片和独立 GET 回读；`BotOpenID` 从 bot info 获取精确 open_id。发送内容、凭据和 SDK 错误不进入公开日志；平台明确拒绝只返回固定错误码，网络／响应不明包装 `output.ErrUnknown`。SDK v3.14 不重试 timeout/EOF/反序列化不明；其内部只重试未连接的 dial 失败或明确 token-invalid 响应。业务层不自动重发 unknown。

测试不使用真实飞书或 DB：合作式 fake 覆盖真实 ready、取消、断线、计数、迟到回调、统一关闭预算和顺序重复关闭；固定 SDK loopback HTTP/WS fixture 验证 typed ACK200、unknown ACK500、日志静音及真实 Start/worker 回收。新增 chat fixture 用实际 WS 帧验证群／单聊／unsupported 回调和 Bot 忽略；HTTP fixture 验证 token、原聊天创建、PATCH、独立 GET、明确拒绝与 unknown 不重发。S02 的 RED/GREEN 和包 race 证据在 `.private/story-s02/feishu-output/`，S01 原证据保持不变。
