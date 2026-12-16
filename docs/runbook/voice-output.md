# 语音回复

本机实现百度同步TTS。需要已有有效BAIDU_API_KEY和ffmpeg／ffprobe；飞书App需要已有文件上传／消息发送权限。服务日志不会记录Key或TTS正文，转码完成即清理本机临时文件。首次配置先用短中英文请求验证账户实际可用，不仅检查HTTP状态。

```yaml
voice_output:
  enabled: true
  provider: baidu
  credential_ref: BAIDU_API_KEY
  voice: "5003"
  timeout: 90s
```

凭据写入本机私有env，保留原Tool key及其他值，不写到模型配置。修改后使用现有controller重启；通过`service restart --after-run <run> --after 1m`安排当前回复送达后重启。模板默认关闭；未开启或凭据缺失时标签回复明确回退文字，不把成功Run改成模型失败。

安装全局Skill：

```bash
python3 scripts/install_reply_skill.py
python3 scripts/install_reply_skill.py --check
```

源为`skills/feishu-reply/SKILL.md`，安装到当前主机用户`~/.agents/skills/feishu-reply/SKILL.md`。三个Runtime的宿主指令提供短索引；SDK HOME隔离时仍按精确文件只读加载。安装后不修改Profile快照；使用新会话自然请求，检查原生Read／view_file及实际语音回复，不能仅凭文件存在或模型自称加载确认。

用户可以说“以后都用语音回复”“这一段用语音，其他用文字”“发回这张图，并用语音读其中的英语，再用英语提问”。同一原生会话记住持续偏好；改回文字或/new后按当前会话处理。标签用于Agent final输出，用户无需手写：

```text
文字说明
[[VOICE]]Apple. What fruit do you like?[[/VOICE]]
文字结束
```

VOICE闭合且不嵌套，不与旧SEND混用；代码示例不触发TTS。语音每450字符按句子／词边界拆段，两种模式均按顺序独立发送；work卡片仍显示状态。英语原文直接朗读，不强制翻译。silent计划不发送也不合成。

排障按receipt→Run→voice投递槽→speech_synthesized／speech_upload_result日志→实际消息GET定位。下载己方音频用同App和原上传file_key的file/get，不能用增强消息展示key替换；ffprobe应为opus，duration与日志毫秒一致，下载hash应匹配audio_sha256。日志内file_key及消息ID留在私有证据，不复制到公开文档。

已知TTS／上传失败：当前段以文字返回并说明后续未发送；Run可succeeded而Delivery failed。消息创建unknown不盲重发。/stop或/new在语音投递期取消剩余片段，已发送语音不撤回；待Worker释放后才能安排重启。供应商不自动切换；仅使用下文档所列实际后端，不把未验证供应商当可用路线。账号和验证边界见[引擎](../engines.md)与[验证](../verification.md)。
