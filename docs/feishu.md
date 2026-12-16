# 飞书应用配置

使用[飞书开放平台](https://open.feishu.cn/)的企业自建应用。每个App只运行一个Receiver；另一实例不会成为镜像，平台可能随机分流事件。

## 基础消息路径

1. 创建自建应用并启用机器人能力，记录App ID和App Secret。
2. 在事件与回调配置里选择**长连接**接收事件，订阅`im.message.receive_v1`（接收消息）。本服务主动建立WebSocket，不需要公网Webhook入口。
3. 开通机器人收发消息、单聊消息和群@消息相关权限；发布版本/应用权限到你实际测试的租户与用户范围。
4. 将机器人加入目标群，或在飞书打开机器人单聊。群中初次建议精确@；未@群消息的全量接收需要额外权限。

官方[消息事件说明](https://open.feishu.cn/document/server-docs/im-v1/message/events/receive)会随平台更新，控制台的当前权限提示为准。常见权限标识包括`im:message`、`im:message:send_as_bot`、`im:message.p2p_msg:readonly`、`im:message.group_at_msg:readonly`；全量非@群消息涉及`im:message.group_msg`，可能需要管理员审批。不要以“发送权限已开”推定接收权限也已开。

## 私有凭据与登记

编辑`.private/dev/env`，追加：

```dotenv
FEISHU_APP_SECRET=YOUR_PRIVATE_APP_SECRET
```

这是占位示例；实际值仅保存在本机私有文件。CLI不接收Secret明文参数：

```bash
mkdir -p "$HOME/workspaces/my-agent"
.runtime/anybot app create --name my-agent \
  --feishu-app-id YOUR_APP_ID --secret-env FEISHU_APP_SECRET \
  --workspace "$HOME/workspaces/my-agent" --profile codex-native \
  --trigger mention_only --enabled
```

App变更写pending；正常启动/重启在接收与调度前应用。将配置`runtime.mode`设`chat`后重启，检查`doctor`及真实消息。应用已删除、未发布、Bot未启用、可见范围错误、权限缺失或账号模型不可用都可能阻断接入；修复外部配置后再启动，不能假造ready。

## 文件、文档与语音

- 图片/文件下载、上传、普通音视频文件处理需要对应消息/资源权限；Bot只能读取其可访问的消息资源。
- 文档工具需要docx、Drive、评论、导出、协作者等对应操作权限和文档访问权。通常还需`docx:document`、`drive:drive`等范围，按实际工具及平台缺失权限提示配置。
- Owner转移到消息发起人、第三方文档访问、链接分享与写入权限是不同条件，不能只凭一个成功HTTP响应宣称全部具备。
- TTS最终通过文件上传和消息发送投递，另需语音提供方凭据，见[语音输出](runbook/voice-output.md)。

按需授权并用实际对象验证，不保证一个固定权限包能涵盖所有租户/文档策略。文档高风险操作仍保留preview/apply和revision检查。

## 验证顺序

先验证一条真实文本→模型回复→飞书可读；再验证附件、文档、计划。仅WebSocket连接成功不是模型或文档验收。可在专用群用另一个机器人精确@被测Bot驱动，但需要平台允许机器人来源事件；报告要标明Bot来源，不能当作真人非@群消息的证明。
