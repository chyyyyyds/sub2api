"""生成无客户数据的中文验收文档；依赖 reportlab、python-docx、pypdf。"""
from pathlib import Path
from reportlab.pdfgen import canvas
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.cidfonts import UnicodeCIDFont
from docx import Document
from pypdf import PdfReader, PdfWriter

directory = Path(__file__).resolve().parent
pdfmetrics.registerFont(UnicodeCIDFont("STSong-Light"))
pdf = canvas.Canvas(str(directory / "lesson.pdf"), invariant=1)
for page in range(1, 11):
    pdf.setFont("STSong-Light", 18)
    pdf.drawString(72, 760, "初读文本，明观点" if page == 10 else f"第 {page} 页：课文阅读测试")
    pdf.showPage()
pdf.save()

pdf = canvas.Canvas(str(directory / "blank.pdf"), invariant=1)
pdf.showPage()
pdf.save()
writer = PdfWriter()
writer.append(PdfReader(directory / "lesson.pdf"))
writer.encrypt("local-document-test-password")
writer.write(directory / "encrypted.pdf")

document = Document()
document.add_heading("教学目标", level=1)
document.add_paragraph("理解作者的观点", style="List Number")
document.add_paragraph("学习作者鲜明的立场和严密的论证", style="List Number")
table = document.add_table(rows=2, cols=2)
for cell, text in zip(table.rows[0].cells, ["活动", "内容"]):
    cell.text = text
for cell, text in zip(table.rows[1].cells, ["初读", "明观点"]):
    cell.text = text
document.save(directory / "lesson.docx")
