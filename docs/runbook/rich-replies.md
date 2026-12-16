# 富文本与长回复

S11在互动回复、非静默Prompt计划及VOICE外文字中自动处理常见Markdown和平台长度。无需新的标签或配置；普通短work回复仍在工作卡，复杂／长正文使用独立消息；companion保留SEND逻辑分段并在段内自动拆分。Script独立有界输出路径不在本期改造范围。

直接要求“输出一份带标题、列表、链接和代码的完整报告”即可。常见Markdown经原生post.md发送；work卡片保留进度和最终状态，正文不重复贴两遍。进展太长时明确显示节选，完整final另行交付。原始final保存在历史中，不被显示层改写。

框架按实际JSON二次编码计算保守16KiB消息预算；work内联正文预算6KiB。中文／emoji按UTF-8处理；优先段落和完整代码块。长代码块按行续段，保留语言并补闭合／重开围栏；极长单行或未闭合围栏改为可读原文text，正文不截尾。补入的显示围栏不属于原final，完整性核查需仅剥明确续段围栏，不能删除所有空白后比较。

卡片明确被拒绝时停止尝试卡片，用文字说明并交付正文；已有富文本／VOICE正文计划继续，不重复语音内容。post明确被拒绝时当前段以text交付后继续后续段。原失败尝试和reply_fallback分别留槽，最终正文成功送达可记Delivery sent；native Run状态不因显示失败改写。

发送unknown不按明确拒绝处理，不自动降级重发；排查时先读原消息和投递记录。/stop、/new停止未发送片段，已发送不撤回；已进入消息创建的在途片段可能unknown。owner保持到实际投递结束，S09延时重启仍等待完整回复和宿主通知sent。

S10的VOICE／SEND互斥继续有效。VOICE格式错误以文字完整分段返回、Delivery failed；TTS中途失败仍说明当前段并停止后续，不被普通post降级规则改变。silent计划不发送任何段。

排查顺序：当前build／PID→receipt→Run.final_text→awb_delivery_slots的kind／segment／state→实际消息GET。post的GET可能同时返回legacy content和content_v2；后者保留Markdown源，可能另有一层JSON转义，必须保留原始响应并精确核对，不用任意去空白掩盖差异。外部验收方法见[运行验证](../sop/runtime-and-external-validation.md)。

更新全局Skill仍用`python3 scripts/install_reply_skill.py`／`--check`，不改Profile指纹或旧Session／计划快照；新说明在原feishu-reply内，不另建Skill系统。
