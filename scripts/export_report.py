import os
import re
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.patches import FancyBboxPatch

from docx import Document
from docx.enum.table import WD_TABLE_ALIGNMENT
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.oxml import OxmlElement
from docx.oxml.ns import qn
from docx.shared import Inches, Pt, RGBColor

from reportlab.lib import colors
from reportlab.lib.enums import TA_CENTER, TA_JUSTIFY, TA_LEFT
from reportlab.lib.pagesizes import A4
from reportlab.lib.styles import ParagraphStyle
from reportlab.lib.units import mm
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.platypus import (
    Image as RLImage,
    KeepTogether,
    Paragraph,
    Preformatted,
    SimpleDocTemplate,
    Spacer,
    Table,
    TableStyle,
)
from PIL import Image as PILImage

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DOCS_DIR = os.path.join(REPO_ROOT, "docs")
FIG_DIR = os.path.join(DOCS_DIR, "figures")
MD_PATH = os.path.join(DOCS_DIR, "REPORT.md")
PDF_PATH = os.path.join(DOCS_DIR, "REPORT.pdf")
DOCX_PATH = os.path.join(DOCS_DIR, "REPORT.docx")
ARCH_PNG = os.path.join(FIG_DIR, "fig0_architecture.png")


def generate_arch_figure():
    os.makedirs(FIG_DIR, exist_ok=True)
    plt.rcParams["font.sans-serif"] = ["Microsoft YaHei", "SimHei", "DejaVu Sans"]
    plt.rcParams["axes.unicode_minus"] = False

    fig, ax = plt.subplots(figsize=(10.6, 3.8), dpi=300)
    ax.set_xlim(0, 100)
    ax.set_ylim(0, 38)
    ax.axis("off")

    def box(x, y, w, h, title, lines, fc, ec, tc="#1B365D", title_size=9.5, body_size=8.0, ls="-"):
        patch = FancyBboxPatch(
            (x, y), w, h, boxstyle="round,pad=0.4,rounding_size=1.0",
            facecolor=fc, edgecolor=ec, linewidth=1.4, linestyle=ls
        )
        ax.add_patch(patch)
        ax.text(x + w / 2, y + h - 2.2, title, ha="center", va="top",
                fontsize=title_size, fontweight="bold", color=tc)
        for idx, ln in enumerate(lines):
            ax.text(x + w / 2, y + h - 4.7 - idx * 2.35, ln, ha="center", va="top",
                    fontsize=body_size, color="#243B53")

    def arrow(x1, y1, x2, y2, both=False, col="#1B365D"):
        style = "<->" if both else "->"
        ax.annotate(
            "", xy=(x2, y2), xytext=(x1, y1),
            arrowprops=dict(arrowstyle=style, color=col, lw=1.35, shrinkA=2, shrinkB=2)
        )

    # Full Node outer frame
    outer = FancyBboxPatch(
        (26, 1.5), 72.5, 35.0, boxstyle="round,pad=0.3,rounding_size=1.2",
        facecolor="#F6F9FC", edgecolor="#1B365D", linewidth=1.5, linestyle="--"
    )
    ax.add_patch(outer)
    ax.text(27.8, 35.1, "全节点 (Full Node — 纯 Go 标准库，零外部依赖)",
            fontsize=10, fontweight="bold", color="#1B365D", va="top")

    # Left clients
    box(1.2, 22.5, 20.5, 11.2, "CLI 客户端",
        ["wallet / send / mine", "status / balance / tx", "本地 HTTP JSON RPC"],
        "#EBF3FA", "#2E86AB")
    box(1.2, 3.0, 20.5, 14.5, "独立 SPV 轻节点",
        ["仅同步 116B 区块头", "校验 PoW/LWMA/Chainwork", "本地验证 Merkle / SMT", "当场拆穿恶意全节点"],
        "#E6F7F4", "#00A896", tc="#006D62")

    # Internal node blocks
    box(28.0, 22.5, 32.0, 10.2, "原生 TCP 二进制 P2P 网络层",
        ["Version/VerAck 握手与邻居发现", "Inv/GetData 去重 · Headers-First", "指数 BlockLocator · Proof 响应"],
        "#FFFFFF", "#2E86AB")
    box(63.2, 22.5, 33.5, 10.2, "费率优先 + RBF 交易池 & 区块 DAG",
        ["按 fee/byte 排序 · 支持 RBF 替换", "累计工作量最重链 (Chainwork)", "分叉重组 (Reorg) 与孤块回池"],
        "#FFFFFF", "#F18F01", tc="#9C5700")

    box(28.0, 3.2, 32.0, 15.8, "硬件友好 PoW 共识引擎",
        ["• 116B 定长头 (严格 2 SHA-256 组)", "• Chunk 0 Midstate 预计算 (0 alloc)", "• 64B Cache-Line 对齐多核 SPMD", "• 256-bit nBits + LWMA-1 调难"],
        "#FFF8F0", "#C73E1D", tc="#9E2A14")
    box(63.2, 3.2, 33.5, 15.8, "四级并行区块验证流水线",
        ["Stage 1: 多核无状态 ECDSA 验签", "Stage 2: Static DAG / Block-STM", "Stage 3: 8路前缀分片并行 SMT", "Stage 4: 节点隔离 CRC32 WAL"],
        "#F0F7FF", "#1B365D", tc="#1B365D")

    arrow(22.1, 28.0, 27.6, 28.0)
    arrow(22.1, 11.0, 27.6, 25.0, both=True, col="#00A896")
    arrow(60.4, 27.6, 62.8, 27.6, both=True)
    arrow(79.8, 22.1, 79.8, 19.4, both=True)
    arrow(60.4, 11.0, 62.8, 11.0)

    fig.tight_layout(pad=0.2)
    fig.savefig(ARCH_PNG, bbox_inches="tight")
    plt.close(fig)


def parse_blocks(md_text):
    lines = md_text.splitlines()
    blocks = []
    i = 0
    while i < len(lines):
        line = lines[i]
        stripped = line.strip()
        if not stripped or stripped == "---":
            i += 1
            continue
        if stripped.startswith("```"):
            lang = stripped[3:].strip()
            code_lines = []
            i += 1
            while i < len(lines) and not lines[i].strip().startswith("```"):
                code_lines.append(lines[i])
                i += 1
            i += 1
            blocks.append(("code", lang, "\n".join(code_lines)))
            continue
        if stripped.startswith("#"):
            m = re.match(r"^(#+)\s+(.*)$", stripped)
            if m:
                blocks.append(("heading", len(m.group(1)), m.group(2).strip()))
                i += 1
                continue
        if stripped.startswith(">"):
            quote_lines = []
            while i < len(lines) and lines[i].strip().startswith(">"):
                quote_lines.append(lines[i].strip()[1:].strip())
                i += 1
            blocks.append(("quote", " ".join(quote_lines)))
            continue
        m_img = re.match(r"^!\[(.*?)\]\((.*?)\)$", stripped)
        if m_img:
            blocks.append(("image", m_img.group(1), m_img.group(2)))
            i += 1
            continue
        if stripped.startswith("|") and i + 1 < len(lines) and re.match(r"^\|[\s:\-|]+\|$", lines[i + 1].strip()):
            rows = []
            while i < len(lines) and lines[i].strip().startswith("|"):
                cells = [c.strip() for c in lines[i].strip().strip("|").split("|")]
                rows.append(cells)
                i += 1
            header = rows[0]
            body = rows[2:] if len(rows) > 2 else []
            blocks.append(("table", header, body))
            continue
        if re.match(r"^(\-|\*|\d+\.)\s+", stripped):
            items = []
            ordered = bool(re.match(r"^\d+\.\s+", stripped))
            while i < len(lines) and (re.match(r"^\s*(\-|\*|\d+\.)\s+", lines[i]) or (lines[i].startswith("  ") and lines[i].strip())):
                s = lines[i].strip()
                if re.match(r"^(\-|\*|\d+\.)\s+", s):
                    text = re.sub(r"^(\-|\*|\d+\.)\s+", "", s)
                    indent = len(lines[i]) - len(lines[i].lstrip())
                    items.append((indent, text))
                elif items:
                    prev_ind, prev_txt = items[-1]
                    items[-1] = (prev_ind, prev_txt + " " + s)
                i += 1
            blocks.append(("list", ordered, items))
            continue
        para_lines = []
        while i < len(lines) and lines[i].strip() and not lines[i].strip().startswith(("#", ">", "|", "```", "![", "---")) and not re.match(r"^(\-|\*|\d+\.)\s+", lines[i].strip()):
            para_lines.append(lines[i].strip())
            i += 1
        blocks.append(("para", " ".join(para_lines)))
    return blocks


def clean_math_unicode(text):
    # Ordered longest-first so \leftrightarrow is replaced before \le!
    # All replacement glyphs are verified present in Microsoft YaHei (MSYH).
    reps = [
        (r"\leftrightarrow", " <-> "),
        (r"\text{活跃账户数}", "活跃账户数"),
        (r"\text{ILP}_{\text{avg}}", "ILP_avg"),
        (r"\text{lastWave}", "lastWave"),
        (r"\text{target}", "target"),
        (r"\text{From}_i", "From[i]"),
        (r"\text{To}_i", "To[i]"),
        (r"\text{Work}", "Work"),
        (r"\text{wave}", "wave"),
        (r"\text{Tx0}", "Tx0"),
        (r"\text{Tx1}", "Tx1"),
        (r"\text{ B}", " B"),
        (r"\lfloor", "floor("),
        (r"\rfloor", ")"),
        (r"\log_2", "log2"),
        (r"\log", "log"),
        (r"\times", "×"),
        (r"\dots", "…"),
        (r"\sum", "∑"),
        (r"\max", "max"),
        (r"\le", "≤"),
        (r"\ge", "≥"),
        (r"\to", "→"),
        (r"2^{256}", "2^256"),
    ]
    def sub_math(m):
        inner = m.group(1).strip()
        for k, v in reps:
            inner = inner.replace(k, v)
        inner = inner.replace("{", "").replace("}", "")
        return inner
    text = re.sub(r"\$\$(.*?)\$\$", sub_math, text)
    text = re.sub(r"\$(.*?)\$", sub_math, text)
    return text


def rl_inline(text):
    text = clean_math_unicode(text)
    text = text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
    def code_repl(m):
        inner = m.group(1)
        # Keep MSYH if the inline code contains non-ASCII/Chinese characters.
        if any(ord(ch) > 127 for ch in inner):
            return f'<font name="MSYH" size="8.8" color="#0F172A">{inner}</font>'
        return f'<font name="Consolas" size="8.5" color="#0F172A">{inner}</font>'
    text = re.sub(r"`([^`]+)`", code_repl, text)
    text = re.sub(r"\*\*([^*]+)\*\*", r'<font name="MSYH-Bold">\1</font>', text)
    return text


def rl_scaled_image(path, max_w, max_h):
    with PILImage.open(path) as im:
        w, h = im.size
    ratio = min(max_w / w, max_h / h)
    return RLImage(path, width=w * ratio, height=h * ratio)


def export_pdf(blocks):
    pdfmetrics.registerFont(TTFont("MSYH", r"C:\Windows\Fonts\msyh.ttc", subfontIndex=0))
    pdfmetrics.registerFont(TTFont("MSYH-Bold", r"C:\Windows\Fonts\msyhbd.ttc", subfontIndex=0))
    consolas_path = r"C:\Windows\Fonts\consola.ttf"
    if os.path.exists(consolas_path):
        pdfmetrics.registerFont(TTFont("Consolas", consolas_path))
    else:
        pdfmetrics.registerFont(TTFont("Consolas", r"C:\Windows\Fonts\cour.ttf"))

    navy = colors.HexColor("#1B365D")
    teal = colors.HexColor("#00A896")
    dark = colors.HexColor("#1F2933")
    slate = colors.HexColor("#486581")
    light_bg = colors.HexColor("#F0F5FA")
    zebra = colors.HexColor("#F8FAFC")
    border = colors.HexColor("#CBD5E1")

    st_h1 = ParagraphStyle("H1", fontName="MSYH-Bold", fontSize=13.0, leading=18, textColor=navy, spaceAfter=5)
    st_h2 = ParagraphStyle("H2", fontName="MSYH-Bold", fontSize=12.2, leading=17, textColor=navy, spaceBefore=12, spaceAfter=5, keepWithNext=True)
    st_h3 = ParagraphStyle("H3", fontName="MSYH-Bold", fontSize=10.6, leading=15, textColor=colors.HexColor("#243B53"), spaceBefore=9, spaceAfter=4, keepWithNext=True)
    st_h4 = ParagraphStyle("H4", fontName="MSYH-Bold", fontSize=9.8, leading=14, textColor=slate, spaceBefore=7, spaceAfter=3, keepWithNext=True)
    st_body = ParagraphStyle("Body", fontName="MSYH", fontSize=9.5, leading=15.2, textColor=dark, alignment=TA_JUSTIFY, spaceAfter=4.5, wordWrap="CJK")
    st_meta = ParagraphStyle("Meta", fontName="MSYH", fontSize=9.0, leading=14, textColor=navy, backColor=light_bg, borderPadding=6, borderColor=border, borderWidth=0.6, spaceAfter=8)
    st_li = ParagraphStyle("LI", fontName="MSYH", fontSize=9.4, leading=14.8, textColor=dark, leftIndent=14, firstLineIndent=-9, spaceAfter=2.5, wordWrap="CJK")
    st_li_sub = ParagraphStyle("LISub", fontName="MSYH", fontSize=9.2, leading=14.4, textColor=dark, leftIndent=26, firstLineIndent=-9, spaceAfter=2, wordWrap="CJK")
    st_th = ParagraphStyle("TH", fontName="MSYH-Bold", fontSize=8.0, leading=10.5, textColor=colors.white, alignment=TA_LEFT, wordWrap="CJK")
    st_td = ParagraphStyle("TD", fontName="MSYH", fontSize=7.8, leading=10.5, textColor=dark, alignment=TA_LEFT, wordWrap="CJK")
    st_cap = ParagraphStyle("Cap", fontName="MSYH", fontSize=8.5, leading=12, textColor=slate, alignment=TA_CENTER, spaceBefore=3, spaceAfter=8)
    st_code = ParagraphStyle("Code", fontName="Consolas", fontSize=6.8, leading=9.6, textColor=colors.HexColor("#0F172A"))

    page_w = A4[0] - 30 * mm

    story = []
    for blk in blocks:
        kind = blk[0]
        if kind == "heading":
            lvl, txt = blk[1], blk[2]
            st = {1: st_h1, 2: st_h2, 3: st_h3}.get(lvl, st_h4)
            story.append(Paragraph(rl_inline(txt), st))
            if lvl == 1:
                # Subtle navy accent bar under document title
                tbar = Table([[""]], colWidths=[page_w], rowHeights=[1.5])
                tbar.setStyle(TableStyle([("BACKGROUND", (0, 0), (-1, -1), navy)]))
                story.append(tbar)
                story.append(Spacer(1, 6))
        elif kind == "quote":
            story.append(Paragraph(rl_inline(blk[1]), st_meta))
        elif kind == "para":
            story.append(Paragraph(rl_inline(blk[1]), st_body))
        elif kind == "list":
            ordered, items = blk[1], blk[2]
            top_idx = 0
            for ind, txt in items:
                if ind < 2:
                    top_idx += 1
                    bullet = f"{top_idx}. " if ordered else "• "
                    story.append(Paragraph(f'<font name="MSYH-Bold" color="#1B365D">{bullet}</font>' + rl_inline(txt), st_li))
                else:
                    story.append(Paragraph('<font color="#00A896">◦ </font>' + rl_inline(txt), st_li_sub))
            story.append(Spacer(1, 3))
        elif kind == "table":
            header, body = blk[1], blk[2]
            ncols = len(header)
            data = [[Paragraph(rl_inline(c), st_th) for c in header]]
            for row in body:
                padded = (row + [""] * ncols)[:ncols]
                data.append([Paragraph(rl_inline(c), st_td) for c in padded])

            # Heuristic proportional column widths based on max char weight
            weights = []
            for j in range(ncols):
                mx = max(len(clean_math_unicode(header[j])), *(len(clean_math_unicode(r[j])) if j < len(r) else 1 for r in body))
                weights.append(max(mx, 4))
            tot_w = sum(weights)
            col_widths = [page_w * (w / tot_w) for w in weights]

            tbl = Table(data, colWidths=col_widths, repeatRows=1)
            style_cmds = [
                ("BACKGROUND", (0, 0), (-1, 0), navy),
                ("GRID", (0, 0), (-1, -1), 0.4, border),
                ("VALIGN", (0, 0), (-1, -1), "MIDDLE"),
                ("LEFTPADDING", (0, 0), (-1, -1), 4),
                ("RIGHTPADDING", (0, 0), (-1, -1), 4),
                ("TOPPADDING", (0, 0), (-1, -1), 3.5),
                ("BOTTOMPADDING", (0, 0), (-1, -1), 3.5),
            ]
            for r_idx in range(1, len(data)):
                if r_idx % 2 == 0:
                    style_cmds.append(("BACKGROUND", (0, r_idx), (-1, r_idx), zebra))
            tbl.setStyle(TableStyle(style_cmds))
            story.append(Spacer(1, 3))
            story.append(tbl)
            story.append(Spacer(1, 7))
        elif kind == "code":
            lang, code = blk[1], blk[2]
            if lang == "mermaid":
                img = rl_scaled_image(ARCH_PNG, page_w, 72 * mm)
                cap = Paragraph("图 0：Campus-Chain v3 总体分层架构与 SPV 核验交互图", st_cap)
                story.append(KeepTogether([Spacer(1, 4), img, cap]))
            else:
                # Wrap long lines cleanly inside a shaded high-contrast A4 code box
                wrapped = []
                for ln in code.splitlines():
                    while len(ln) > 100:
                        wrapped.append(ln[:100])
                        ln = "  " + ln[100:]
                    wrapped.append(ln)
                code_tbl = Table([[Preformatted("\n".join(wrapped), st_code)]], colWidths=[page_w])
                code_tbl.setStyle(TableStyle([
                    ("BACKGROUND", (0, 0), (-1, -1), colors.HexColor("#F1F5F9")),
                    ("BOX", (0, 0), (-1, -1), 0.7, border),
                    ("LINEBEFORE", (0, 0), (0, -1), 2.5, teal),
                    ("LEFTPADDING", (0, 0), (-1, -1), 8),
                    ("RIGHTPADDING", (0, 0), (-1, -1), 8),
                    ("TOPPADDING", (0, 0), (-1, -1), 6),
                    ("BOTTOMPADDING", (0, 0), (-1, -1), 6),
                ]))
                story.append(Spacer(1, 3))
                story.append(code_tbl)
                story.append(Spacer(1, 7))
        elif kind == "image":
            alt, rel = blk[1], blk[2]
            img_path = os.path.join(DOCS_DIR, rel)
            img = rl_scaled_image(img_path, page_w, 78 * mm)
            cap = Paragraph(f"图：{rl_inline(alt)}", st_cap)
            story.append(KeepTogether([Spacer(1, 4), img, cap]))

    def draw_footer(canvas, doc):
        canvas.saveState()
        canvas.setFont("MSYH", 8)
        canvas.setFillColor(slate)
        canvas.drawString(15 * mm, 10 * mm, "Campus-Chain v3 课程项目实验报告")
        canvas.drawRightString(A4[0] - 15 * mm, 10 * mm, f"第 {doc.page} 页")
        canvas.setStrokeColor(teal)
        canvas.setLineWidth(0.5)
        canvas.line(15 * mm, 13.5 * mm, A4[0] - 15 * mm, 13.5 * mm)
        canvas.restoreState()

    doc = SimpleDocTemplate(
        PDF_PATH,
        pagesize=A4,
        leftMargin=15 * mm,
        rightMargin=15 * mm,
        topMargin=15 * mm,
        bottomMargin=17 * mm,
        title="Campus-Chain v3 课程项目实验报告",
    )
    doc.build(story, onFirstPage=draw_footer, onLaterPages=draw_footer)
    print(f"Exported PDF:  {PDF_PATH} ({os.path.getsize(PDF_PATH):,} bytes)")


def set_cell_shading(cell, fill_hex):
    tcPr = cell._tc.get_or_add_tcPr()
    shd = OxmlElement("w:shd")
    shd.set(qn("w:fill"), fill_hex)
    tcPr.append(shd)


def set_table_borders(table):
    tblPr = table._tbl.tblPr
    borders = OxmlElement("w:tblBorders")
    for side in ("top", "left", "bottom", "right", "insideH", "insideV"):
        el = OxmlElement(f"w:{side}")
        el.set(qn("w:val"), "single")
        el.set(qn("w:sz"), "4")
        el.set(qn("w:color"), "CBD5E1")
        borders.append(el)
    tblPr.append(borders)


def add_formatted_runs(p, text, base_size=10, color=None):
    text = clean_math_unicode(text)
    tokens = re.split(r"(\*\*[^*]+\*\*|`[^`]+`)", text)
    for tok in tokens:
        if not tok:
            continue
        if tok.startswith("**") and tok.endswith("**"):
            r = p.add_run(tok[2:-2])
            r.bold = True
            r.font.name = "Microsoft YaHei"
            r.font.size = Pt(base_size)
        elif tok.startswith("`") and tok.endswith("`"):
            r = p.add_run(tok[1:-1])
            r.font.name = "Consolas"
            r.font.size = Pt(max(base_size - 1, 8))
            r.font.color.rgb = RGBColor(0x0F, 0x17, 0x2A)
        else:
            r = p.add_run(tok)
            r.font.name = "Microsoft YaHei"
            r.font.size = Pt(base_size)
        if color is not None:
            r.font.color.rgb = color


def export_docx(blocks):
    doc = Document()
    for sec in doc.sections:
        sec.top_margin = Inches(0.7)
        sec.bottom_margin = Inches(0.7)
        sec.left_margin = Inches(0.7)
        sec.right_margin = Inches(0.7)

    style = doc.styles["Normal"]
    style.font.name = "Microsoft YaHei"
    style.font.size = Pt(10)

    navy = RGBColor(0x1B, 0x36, 0x5D)
    slate = RGBColor(0x33, 0x4E, 0x68)

    for blk in blocks:
        kind = blk[0]
        if kind == "heading":
            lvl, txt = blk[1], blk[2]
            p = doc.add_paragraph()
            p.paragraph_format.space_before = Pt(11 if lvl <= 2 else 7)
            p.paragraph_format.space_after = Pt(4)
            p.paragraph_format.keep_with_next = True
            sz = {1: 16, 2: 13, 3: 11, 4: 10.2}.get(lvl, 10)
            r = p.add_run(clean_math_unicode(txt))
            r.bold = True
            r.font.name = "Microsoft YaHei"
            r.font.size = Pt(sz)
            r.font.color.rgb = navy
        elif kind == "quote":
            p = doc.add_paragraph()
            p.paragraph_format.space_after = Pt(8)
            add_formatted_runs(p, blk[1], base_size=9.5, color=slate)
        elif kind == "para":
            p = doc.add_paragraph()
            p.paragraph_format.space_after = Pt(5)
            p.paragraph_format.line_spacing = 1.32
            add_formatted_runs(p, blk[1], base_size=10)
        elif kind == "list":
            ordered, items = blk[1], blk[2]
            top_idx = 0
            for ind, txt in items:
                p = doc.add_paragraph()
                p.paragraph_format.left_indent = Inches(0.24 if ind < 2 else 0.48)
                p.paragraph_format.space_after = Pt(2.5)
                if ind < 2:
                    top_idx += 1
                    prefix = f"{top_idx}. " if ordered else "• "
                else:
                    prefix = "◦ "
                r = p.add_run(prefix)
                r.bold = True
                r.font.name = "Microsoft YaHei"
                r.font.size = Pt(10)
                add_formatted_runs(p, txt, base_size=10)
        elif kind == "table":
            header, body = blk[1], blk[2]
            tbl = doc.add_table(rows=1 + len(body), cols=len(header))
            tbl.alignment = WD_TABLE_ALIGNMENT.CENTER
            set_table_borders(tbl)
            for j, htxt in enumerate(header):
                cell = tbl.rows[0].cells[j]
                set_cell_shading(cell, "1B365D")
                p = cell.paragraphs[0]
                p.paragraph_format.space_after = Pt(2)
                r = p.add_run(clean_math_unicode(htxt))
                r.bold = True
                r.font.name = "Microsoft YaHei"
                r.font.size = Pt(8.2)
                r.font.color.rgb = RGBColor(0xFF, 0xFF, 0xFF)
            for i, row in enumerate(body):
                for j, val in enumerate(row):
                    if j >= len(header):
                        continue
                    cell = tbl.rows[i + 1].cells[j]
                    if i % 2 == 1:
                        set_cell_shading(cell, "F8FAFC")
                    p = cell.paragraphs[0]
                    p.paragraph_format.space_after = Pt(2)
                    add_formatted_runs(p, val, base_size=8.2)
            doc.add_paragraph().paragraph_format.space_after = Pt(2)
        elif kind == "code":
            lang, code = blk[1], blk[2]
            if lang == "mermaid":
                p = doc.add_paragraph()
                p.alignment = WD_ALIGN_PARAGRAPH.CENTER
                p.paragraph_format.keep_with_next = True
                p.add_run().add_picture(ARCH_PNG, width=Inches(6.5))
                cap = doc.add_paragraph()
                cap.alignment = WD_ALIGN_PARAGRAPH.CENTER
                cap.paragraph_format.space_after = Pt(8)
                r = cap.add_run("图 0：Campus-Chain v3 总体分层架构与 SPV 核验交互图")
                r.font.name = "Microsoft YaHei"
                r.font.size = Pt(8.8)
                r.font.color.rgb = slate
            else:
                p = doc.add_paragraph()
                p.paragraph_format.left_indent = Inches(0.12)
                p.paragraph_format.space_after = Pt(6)
                r = p.add_run(code)
                r.font.name = "Consolas"
                r.font.size = Pt(7.5)
        elif kind == "image":
            alt, rel = blk[1], blk[2]
            img_path = os.path.join(DOCS_DIR, rel)
            p = doc.add_paragraph()
            p.alignment = WD_ALIGN_PARAGRAPH.CENTER
            p.paragraph_format.keep_with_next = True
            p.add_run().add_picture(img_path, width=Inches(6.5))
            cap = doc.add_paragraph()
            cap.alignment = WD_ALIGN_PARAGRAPH.CENTER
            cap.paragraph_format.space_after = Pt(8)
            r = cap.add_run(f"图：{alt}")
            r.font.name = "Microsoft YaHei"
            r.font.size = Pt(8.8)
            r.font.color.rgb = slate

    doc.save(DOCX_PATH)
    print(f"Exported DOCX: {DOCX_PATH} ({os.path.getsize(DOCX_PATH):,} bytes)")


def main():
    generate_arch_figure()
    with open(MD_PATH, "r", encoding="utf-8") as f:
        md_text = f.read()
    blocks = parse_blocks(md_text)
    export_pdf(blocks)
    export_docx(blocks)


if __name__ == "__main__":
    main()
