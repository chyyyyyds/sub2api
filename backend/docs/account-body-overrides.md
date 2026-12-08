# 账号正文覆写

适用范围：Anthropic API Key 账号的 Messages 转发、OpenAI 协议转换后的 Anthropic 出站、count_tokens，以及管理员账号自检。默认关闭，不需要数据库迁移。

在账号的新建、编辑或批量编辑中启用“请求正文覆写”，填写需要添加或修改的 JSON 字段。配置与原有请求头覆写独立保存。

## 配置字段

字段保存在账号 API 的 `credentials` 中，读取账号详情时原样回显：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `body_override_enabled` | boolean | 是否启用，默认 false |
| `body_overrides` | object | 要合并的 JSON 对象，最多 64 KiB、嵌套不超过 16 层 |

```json
{
  "credentials": {
    "body_override_enabled": true,
    "body_overrides": {
      "system": [{"type": "text", "text": "额外的系统说明"}],
      "metadata": {"tag": "relay"}
    }
  }
}
```

关闭时提交 `body_override_enabled: false` 和 `body_overrides: {}`，兼容编辑与批量操作的凭据合并语义。

## 合并与客户端保护

- 只对本账号的出站正文处理，不修改入站请求头、账号配置或用户消息。
- 对象递归合并，普通数组和标量覆盖；system 转换为文本块后前置追加，保留原有系统说明。同一请求重试不重复追加。
- VS Code 模拟模板以 `x-anthropic-billing-header:` 开头且包含 `cc_entrypoint=claude-vscode;` 时，出站自动在归因块之后补齐 `You are a Claude agent, built on Anthropic's Claude Agent SDK.` 文本块。已配置这两个连续块时原样保留；已有单段账号配置无需迁移。随后追加客户原始 system；缺省、null、空字符串视为空内容，字符串转为 text block，数组保留原始 block 及其字段。其他正文覆写模板保持原有语义。
- 禁止覆盖 model、messages、stream，避免与调度、计费和响应协议产生冲突。
- 以入站原始特征识别支持客户端。官方 CLI/VS Code 的 `claude-cli/版本`、Claude 桌面 UA、请求上下文的已有识别结果，以及保留归因块和合法 metadata 的中转流量，跳过正文覆写、会话补齐及账号请求头覆写。识别不使用即将覆写的出站 UA，也不是客户端身份的安全认证。
- 管理员账号自检使用独立探测上下文；服务器自己生成的测试模板不会被误当成真实客户端而跳过配置。

如果下游中转把原客户端的 UA、身份提示词和 metadata 全部删除，本站无法恢复原客户端类型，会按普通请求处理。客户端识别采用保守保留策略，不把这些可自报的标记当作鉴权凭证。

## 会话隔离

先读取 `X-Claude-Code-Session-Id` 与 `metadata.user_id` 中的会话标识；也兼容普通 session/conversation 头和顶层 session_id/conversation_id 字符串。`metadata.user_id` 既支持官方新旧格式，也可仅包含 session_id 的 JSON 字符串。

有会话时，使用下游已认证 API Key 的数据库 ID、客户端 device_id（存在时）和原始会话标识派生 UUID。相同 Key 的相同会话跨请求、跨上游账号保持一致，不同 Key 隔离。不依赖 IP、UA、首句问题猜测终端用户。

无会话、头体会话冲突、标识过长或缺失已认证 Key 时，每个入站请求生成新 UUID；同一请求的重试复用。配置中的固定 device_id/session_id 不会用于会话归并。

最终将同一个 UUID 写入出站 `X-Claude-Code-Session-Id` 和 `metadata.user_id` 中的 session_id。后者是 JSON 字符串，包含生成的 device_id、空 account_uuid 和 session_id；其他 metadata 字段保留。静态请求头覆写仍禁止配置会话头。

本功能只保证本地合并、隔离与头体同步；不保证第三方上游接受特定客户端标识或配置内容。
