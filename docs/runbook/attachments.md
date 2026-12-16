# 文件、图片与模型能力配置

支持文件、图片和混合正文；原生语音/视频输入尚未启用。语音输出见[语音输出](voice-output.md)。模型能力和文件处理分开配置，保存文件不保证模型能够理解内容。

## 启用与使用

在私有config.yaml的model_catalog声明provider/model、inputs、file_access及image_routes，参见[配置](../configuration.md)和[示例](../../examples/model-local-files.yaml)。engine_profiles选择同一Provider／model，app_profiles绑定该Profile；通过配置CLI热加载或controller restart生效。凭据和本机登录目录由Profile管理，不写入模型目录。

普通文件需要file_access: local_tools，由Agent本机工具读取宿主准备路径；不是供应商原生任意文件接口。图片始终先保存：模型声明image且固定Adapter路线verified时传原生图片，否则按文件manifest交Agent，即使files/images都未声明也不前置拒绝图片。images仅控制原生编码；签名不适合原生图片的SVG等file仍保存。无目录保持原Profile指纹，不静默换模型。GLM按文件处理图片；其他路线的原生视觉以各自实际证据为准。

用户可发送image、file或含text/at/img的post，顺序保留。群里其他Bot须@才触发Agent；mention_only下未@也可被动存历史/提前归档文件，但不回复、不消费cursor，详见[群历史](group-history.md)。普通file即使扩展/签名是mp3、mp4等仍按文件保存交Agent，不假称使用原生音视频。真正audio/video消息仍在未支持范围；下载错误明确记录。

同条多图＋文字、多文件＋文字均可：正文图片保持出现顺序，post.files附件按数组顺序接在正文后，同一普通文件只保留首次引用，图片重复出现仍保留。content_v2有内容时优先，链接／Markdown／代码／表情保留；仅纯text解析控制命令，代码块里的/new不执行为控制命令。引用在FIFO准备阶段读取指定父消息，合并消息取可见子消息，最多20条，失败标未获取；引用内媒体和卡片嵌入资源不假装已经下载。名片、位置、日程、任务等按结构快照交Agent，不自动执行交互。

附件默认单资源/整条30,000,000字节、4项；已有显式安装限制（如20MiB）不自动改写。原生图片合计5MiB，编码PNG/JPEG/WebP；不适用时交文件路径，不自动缩图。PDF/Office/图片/普通媒体文件的解析依赖Agent当前Runtime和工具，保存不保证读懂，框架不自动安装OCR/转写/抽帧服务。

## 保存、恢复与检查

原始字节保存在受理时canonical Workspace的tmp_file/anybot-input受控子目录，原名仅作metadata。下载通过有界读取、签名／MIME校验、SHA256及.part原子rename；已准备资源才交给模型。awb_attachments与messages.input_parts_json由005迁移新增；资源key复用持久ANYBOT_TOOL_RESULT_KEY加密，升级与重启必须保留原key。

启动将staged／downloading收口失败并清理原Workspace中的.part，不重放输入。ready保留，可沿同原生会话重新读取；更改App CWD不会改历史附件位置。默认保留168h，启动及每小时有界清理到期且无有效Session／在途Run引用的字节；保留expired metadata。/new归档会话，不立即删文件。

通过controller status／HTTP status的profiles.input_kinds和飞书/status确认有效能力。排查依次关联receipt、message、awb_attachments、Run、Delivery与实际GET；ready仅证明下载完成，原生实际读取／图片内容和回复回读才证明模型使用成功。日志／公开报告不包含资源key、文件内容或凭据。
