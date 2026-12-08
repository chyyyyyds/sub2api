# DeepSeek 本地附件解析（第一期）

此功能在 DeepSeek 平台的 HTTP `POST /v1/responses`（含等价 `/responses` 入口）读取 user 消息里的 `input_file`，将文字版 PDF、Word DOC、DOCX 转成 `input_text`。客户仍提交原文件，解析在本机完成，不请求外部接口，不调用 DeepSeek 提取内容。提取后的正文与提示词一同参与内容检查、预留估算及原有上游转发，正文计入上游输入 Token。

## 开关与依赖

默认对 DeepSeek 平台开启；其他平台保留原生文件行为。可通过以下 YAML 配置关闭，环境变量等价于 `GATEWAY_DISABLE_LOCAL_DOCUMENT_PARSING=true`：

```yaml
gateway:
  disable_local_document_parsing: true
```

Dockerfile 已包含 `poppler-utils`、`poppler-data`、`antiword` 和 `util-linux-misc`。Linux 二进制部署也必须安装这些工具，并确保 `pdftotext`、`antiword`、`prlimit` 在进程 PATH 中。Windows 开发机可以使用隔离 Linux 容器测试；不需要 Java。

## 客户端请求

请求字段及错误字段的 OpenAPI 描述见 `local-document-parsing.openapi.yaml`。附件必须位于 `input[].content[]`，消息角色为 `user`：

```json
{
  "model": "deepseek-v4.1-flash",
  "stream": false,
  "input": [{
    "role": "user",
    "content": [
      {"type": "input_text", "text": "请抄出 PDF 第 10 页的活动标题"},
      {"type": "input_file", "filename": "课文.pdf", "file_data": "data:application/pdf;base64,此处填写完整文件的Base64"}
    ]
  }]
}
```

`file_data` 支持标准 Base64 和 Base64 data URI。文件名必须含 `.pdf`、`.doc` 或 `.docx`，同时检查实际文件头，不根据 MIME 声明选择执行程序。目录部分和控制字符会从展示的文件名中移除。原附件 part 会整体替换；图片、提示词、工具、请求参数和其他未知字段保持原样。

## 支持范围

- PDF：逐页提取文字和基础布局，保留从 1 开始的文件实际页码。空白页或图片页保留页码并提示该页未提取到文字，不会假装识别过图片。整份无文字时拒绝请求。
- DOC：antiword 以 UTF-8 输出正文与列表。支持标准二进制 Word DOC；伪装成 DOC 的 HTML、RTF 等格式明确报错。
- DOCX：提取主文档正文、段落和基础表格，恢复直接定义或样式继承的常见自动列表编号（十进制、字母、罗马数字、项目符号）。不保证复杂排版、文本框、公式、批注、页眉页脚、脚注和 Word 打印页码；不输出已删除修订。
- 图片和图表不进行识别；扫描件 OCR 留待第二期。
- 原生 `file_id`、`file_url` 引用，以及 TXT、CSV 等其他格式附件不参与本地解析，保持原请求交给原有链路处理；本功能不保证各上游实际支持这些格式。仅当同一个目标文档同时携带非空原文件内容和引用时，返回来源冲突错误。空值引用字段不会影响原文件解析。
- 第一阶段不提供 Files API、不下载 URL，不接管压缩、Chat Completions、Messages 和 WebSocket 入站请求。复合分组按已解析的实际目标平台判断，其他平台原样保留。

## 资源与错误

需本地解析的单个文件最多 16 MiB，历史消息与本轮合计最多 8 个、32 MiB，启动解析前预检总量；提取正文总量最多 2 MiB。PDF 最多 500 页；DOCX 内部文件最多 2048 个、解压总量最多 64 MiB、正文 XML 最多 32 MiB，样式和编号 XML 分别最多 2 MiB，各类定义最多 4096 个，段落最多 100000 个，嵌套表格最多 16 层。表格、段落均及时累计正文上限。超出上限直接拒绝，不静默截断或概括正文。

每进程最多同时解析两个请求。槽位满时立即返回 429 和 `Retry-After: 1`，不排队持有大附件；无附件、图片、工具和原生引用请求不获取解析槽位。解析墙钟超时为 30 秒，ZIP 成员解压、XML 解码、段落和表格内部均响应取消。Linux 的 PDF/DOC 子进程另限制 512 MiB 地址空间、20 秒 CPU，并禁止 core dump；限制不作用于网关进程。附件处理仍共享主机 CPU 和内存，不能承诺完全零性能开销。

外部程序不经 shell 执行，临时目录独立、文件权限为 0600，请求结束删除临时文件；正文不写日志、不持久化缓存。多轮请求重复带入的文件仍受同一总量限制；一次请求内的账号重试复用已提取正文。

错误返回标准 `error.type`、`error.code`、`error.message`、`error.param`；解析失败发生在上游调用与 SSE 响应开始之前，不把失败伪装成 HTTP 200。工具缺失/临时目录不可用返回 503，目标文档内容、格式、来源冲突返回 400，资源超限返回 413，繁忙返回 429，超时或取消返回 408。

当前实现仅保存在工作区；版本号保持 6.6.6。发布时需将运行工具随应用镜像一起交付。
