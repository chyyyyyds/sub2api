# 文档解析验收样本

`lesson.pdf` 是 10 页中文文字型 PDF，第 10 页包含“初读文本，明观点”。`lesson.docx` 包含教学目标、自动编号列表和表格。`blank.pdf` 用于验证无文字文件报错，`encrypted.pdf` 用于验证加密文件报错。以上文件由本目录的 `generate.py` 生成，无客户数据。

`simple-list.doc` 来自 Apache POI 的公开测试数据（Apache-2.0）：

- 来源：https://github.com/apache/poi/blob/5c08e67cd0055d09e267719098ffe73015ced326/test-data/document/simple-list.doc
- 许可：https://www.apache.org/licenses/LICENSE-2.0

测试容器必须安装 `poppler-utils`、`poppler-data`、`antiword`、`util-linux-misc`（提供 `prlimit`），并设置 `LOCAL_DOCUMENT_REQUIRE_TOOLS=1`，确保真实 PDF/DOC 和子进程资源限制测试不会因缺少工具被跳过。
