import os
import re
import shutil
import subprocess
import sys
import tempfile
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
from matplotlib.patches import FancyBboxPatch

from docx import Document
from docx.enum.table import WD_TABLE_ALIGNMENT
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.opc.constants import RELATIONSHIP_TYPE as RT
from docx.opc.packuri import PackURI
from docx.opc.part import Part
from docx.oxml import OxmlElement, parse_xml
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
    KeepTogether,
    Paragraph,
    Preformatted,
    SimpleDocTemplate,
    Spacer,
    Table,
    TableStyle,
)
from svglib.svglib import svg2rlg

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
DOCS_DIR = os.path.join(REPO_ROOT, "docs")
FIG_DIR = os.path.join(DOCS_DIR, "figures")
MD_PATH = os.path.join(DOCS_DIR, "REPORT.md")
PDF_PATH = os.path.join(DOCS_DIR, "REPORT.pdf")
DOCX_PATH = os.path.join(DOCS_DIR, "REPORT.docx")
ARCH_SVG = os.path.join(FIG_DIR, "fig0_architecture.svg")


def generate_arch_svg(png_dir=None):
    """Render a restrained academic architecture diagram at exact 1:1 LaTeX print width (6.30 in)."""
    os.makedirs(FIG_DIR, exist_ok=True)
    plt.rcParams["font.sans-serif"] = ["SimSun", "Times New Roman", "DejaVu Sans"]
    plt.rcParams["axes.unicode_minus"] = False
    plt.rcParams["svg.fonttype"] = "path"
    plt.rcParams["pdf.fonttype"] = 42

    fig, ax = plt.subplots(figsize=(6.30, 2.55), dpi=300)
    ax.set_xlim(0, 100)
    ax.set_ylim(0, 40)
    ax.axis("off")

    def box(x, y, w, h, title, lines, fc="#FFFFFF", ec="#222222", ls="-", lw=0.85):
        patch = FancyBboxPatch(
            (x, y), w, h, boxstyle="round,pad=0.2,rounding_size=0.4",
            facecolor=fc, edgecolor=ec, linewidth=lw, linestyle=ls
        )
        ax.add_patch(patch)
        ax.text(x + w / 2, y + h - 1.4, title, ha="center", va="top",
                fontsize=7.6, fontweight="bold", color="#111111")
        step = (h - 5.0) / max(len(lines), 1)
        for idx, ln in enumerate(lines):
            ax.text(x + w / 2, y + h - 4.5 - idx * step, ln, ha="center", va="top",
                    fontsize=6.7, color="#222222")

    def arrow(x1, y1, x2, y2, both=False):
        style = "<->" if both else "->"
        ax.annotate(
            "", xy=(x2, y2), xytext=(x1, y1),
            arrowprops=dict(arrowstyle=style, color="#222222", lw=0.85,
                            mutation_scale=8.0, shrinkA=1.0, shrinkB=1.0)
        )

    outer = FancyBboxPatch(
        (25.4, 0.8), 74.0, 38.4, boxstyle="round,pad=0.2,rounding_size=0.5",
        facecolor="#FAFAFA", edgecolor="#333333", linewidth=0.9, linestyle="--"
    )
    ax.add_patch(outer)
    ax.text(26.8, 38.2, "全节点 (Full Node，纯 Go 标准库零依赖实现)",
            fontsize=7.9, fontweight="bold", color="#111111", va="top")

    box(0.5, 23.2, 20.6, 12.6, "CLI 控制客户端",
        ["wallet / send / mine", "status / balance / tx", "本地 HTTP JSON RPC"],
        fc="#F3F5F8")
    box(0.5, 1.6, 20.6, 17.2, "独立 SPV 轻节点",
        ["仅同步 116B 区块头", "校验 PoW / LWMA", "核验 Merkle / SMT", "检测伪造状态证明"],
        fc="#F3F5F8")

    box(27.0, 23.2, 32.6, 12.4, "原生 TCP 二进制 P2P 层",
        ["Version/VerAck 对称握手发现", "Headers-First · BlockLocator", "BIP-152 致密区块 · SPV 证明响应"])
    box(65.0, 23.2, 33.0, 12.4, "交易池与区块 DAG 账本",
        ["168B 定长交易 · 费率优先与 RBF", "累计工作量最重链 (Chainwork)", "分叉重组 (Reorg) 与孤块回池"])

    box(27.0, 1.6, 32.6, 17.2, "硬件友好 PoW 共识引擎",
        ["116B 定长头 (严格 2 SHA-256 分组)", "Chunk 0 Midstate 预计算 (0 alloc)", "64B 缓存行对齐多核 SPMD 穷举", "256-bit nBits + LWMA-1 动态调难"])
    box(65.0, 1.6, 33.0, 17.2, "四级并行区块验证流水线",
        ["Stage 1: 多核低-S ECDSA 验签", "Stage 2: Static DAG / Block-STM", "Stage 3: 8路并行不可变 CoW SMT", "Stage 4: 节点隔离 CRC32 WAL 落盘"])

    arrow(21.4, 29.5, 26.6, 29.5)
    arrow(21.4, 15.0, 26.6, 26.0, both=True)
    arrow(60.0, 29.4, 64.6, 29.4, both=True)
    arrow(81.5, 22.8, 81.5, 19.2, both=True)
    arrow(60.0, 10.2, 64.6, 10.2)

    fig.tight_layout(pad=0.08)
    fig.savefig(ARCH_SVG, format="svg", bbox_inches="tight", pad_inches=0.04)
    fig.savefig(os.path.join(FIG_DIR, "fig0_architecture.pdf"), format="pdf", bbox_inches="tight", pad_inches=0.04)
    if png_dir:
        fig.savefig(os.path.join(png_dir, "fig0_architecture.png"), format="png", dpi=220, bbox_inches="tight", pad_inches=0.04)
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
            blocks.append(("author", " ".join(quote_lines)))
            continue
        m_img = re.match(r"^!\[(.*?)\]\((.*?)\)$", stripped)
        if m_img:
            blocks.append(("image", m_img.group(1), m_img.group(2)))
            i += 1
            continue
        if stripped.startswith("**表") and stripped.endswith("**") and i + 1 < len(lines):
            blocks.append(("table_caption", stripped.strip("*").strip()))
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
        txt = " ".join(para_lines)
        if txt.startswith("**摘") or txt.startswith("**关键词"):
            blocks.append(("abstract", txt))
        else:
            blocks.append(("para", txt))
    return blocks


def clean_math_unicode(text):
    reps = [
        (r"\leftrightarrow", " <-> "),
        (r"\text{活跃账户数}", "活跃账户数"),
        (r"\text{ILP}_{\text{avg}}", "ILP_avg"),
        (r"\text{lastWave}", "lastWave"),
        (r"\text{target}", "target"),
        (r"\text{nonce}", "nonce"),
        (r"\text{offset}", "offset"),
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
        (r"\cdot", "·"),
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


def rl_inline(text, base_font="SimSun", bold_font="SimHei", code_size="8.6"):
    text = clean_math_unicode(text)
    text = text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")
    def code_repl(m):
        inner = m.group(1)
        if any(ord(ch) > 127 for ch in inner):
            return inner
        return f'<font name="CourierNew" size="{code_size}">{inner}</font>'
    text = re.sub(r"`([^`]+)`", code_repl, text)
    text = re.sub(r"\*\*([^*]+)\*\*", rf'<font name="{bold_font}">\1</font>', text)
    return text


def rl_vector_svg(svg_path, max_w, max_h):
    drawing = svg2rlg(svg_path)
    if drawing is None or drawing.width <= 0 or drawing.height <= 0:
        raise RuntimeError(f"failed to parse vector SVG: {svg_path}")
    scale = min(max_w / drawing.width, max_h / drawing.height)
    drawing.width *= scale
    drawing.height *= scale
    drawing.scale(scale, scale)
    drawing.hAlign = "CENTER"
    return drawing


def export_pdf(blocks):
    """LaTeX ctexart-inspired Chinese academic paper layout:
    SimSun body (first-line indent 2 chars), SimHei headings, KaiTi abstract,
    pure black Booktabs three-line tables, vector SVG figures, clean centered page numbers."""
    pdfmetrics.registerFont(TTFont("SimSun", r"C:\Windows\Fonts\simsun.ttc", subfontIndex=0))
    pdfmetrics.registerFont(TTFont("SimHei", r"C:\Windows\Fonts\simhei.ttf"))
    pdfmetrics.registerFont(TTFont("KaiTi", r"C:\Windows\Fonts\simkai.ttf"))
    pdfmetrics.registerFont(TTFont("TimesRoman", r"C:\Windows\Fonts\times.ttf"))
    pdfmetrics.registerFont(TTFont("CourierNew", r"C:\Windows\Fonts\cour.ttf"))

    ink = colors.HexColor("#111111")
    rule_black = colors.HexColor("#000000")
    muted = colors.HexColor("#444444")

    st_title = ParagraphStyle("Title", fontName="SimHei", fontSize=15.5, leading=22, textColor=ink, alignment=TA_CENTER, spaceAfter=8)
    st_author = ParagraphStyle("Author", fontName="SimSun", fontSize=10.5, leading=16, textColor=ink, alignment=TA_CENTER, spaceAfter=14)
    st_abs = ParagraphStyle("Abstract", fontName="KaiTi", fontSize=9.4, leading=15.5, textColor=ink, alignment=TA_JUSTIFY, leftIndent=14, rightIndent=14, spaceAfter=6, wordWrap="CJK")
    st_h2 = ParagraphStyle("H2", fontName="SimHei", fontSize=12.2, leading=18, textColor=ink, spaceBefore=14, spaceAfter=6, keepWithNext=True)
    st_h3 = ParagraphStyle("H3", fontName="SimHei", fontSize=10.6, leading=16, textColor=ink, spaceBefore=10, spaceAfter=4.5, keepWithNext=True)
    st_body = ParagraphStyle("Body", fontName="SimSun", fontSize=10.0, leading=16.5, textColor=ink, alignment=TA_JUSTIFY, firstLineIndent=20, spaceAfter=4.5, wordWrap="CJK")
    st_li = ParagraphStyle("LI", fontName="SimSun", fontSize=9.8, leading=16.0, textColor=ink, alignment=TA_JUSTIFY, leftIndent=24, firstLineIndent=-12, spaceAfter=3.5, wordWrap="CJK")
    st_tcap = ParagraphStyle("TCap", fontName="SimHei", fontSize=9.2, leading=14, textColor=ink, alignment=TA_CENTER, spaceBefore=8, spaceAfter=3, keepWithNext=True)
    st_fcap = ParagraphStyle("FCap", fontName="SimSun", fontSize=9.0, leading=13.5, textColor=ink, alignment=TA_CENTER, spaceBefore=4, spaceAfter=10)
    st_th = ParagraphStyle("TH", fontName="SimHei", fontSize=8.3, leading=11.5, textColor=ink, alignment=TA_LEFT, wordWrap="CJK")
    st_td = ParagraphStyle("TD", fontName="SimSun", fontSize=8.2, leading=11.5, textColor=ink, alignment=TA_LEFT, wordWrap="CJK")
    st_code = ParagraphStyle("Code", fontName="CourierNew", fontSize=6.8, leading=9.8, textColor=ink)

    page_w = A4[0] - 46 * mm
    story = []
    fig_num = 0

    for blk in blocks:
        kind = blk[0]
        if kind == "heading":
            lvl, txt = blk[1], blk[2]
            if lvl == 1:
                story.append(Paragraph(rl_inline(txt, "SimHei", "SimHei"), st_title))
            elif lvl == 2:
                story.append(Paragraph(rl_inline(txt, "SimHei", "SimHei"), st_h2))
            else:
                story.append(Paragraph(rl_inline(txt, "SimHei", "SimHei"), st_h3))
        elif kind == "author":
            story.append(Paragraph(rl_inline(blk[1]), st_author))
        elif kind == "abstract":
            story.append(Paragraph(rl_inline(blk[1], "KaiTi", "SimHei"), st_abs))
        elif kind == "para":
            story.append(Paragraph(rl_inline(blk[1]), st_body))
        elif kind == "list":
            ordered, items = blk[1], blk[2]
            idx = 0
            for _, txt in items:
                idx += 1
                prefix = f"{idx}) " if ordered else "（" + str(idx) + "）"
                story.append(Paragraph(prefix + rl_inline(txt), st_li))
            story.append(Spacer(1, 2))
        elif kind == "table_caption":
            story.append(Paragraph(rl_inline(blk[1], "SimHei", "SimHei"), st_tcap))
        elif kind == "table":
            header, body = blk[1], blk[2]
            ncols = len(header)
            data = [[Paragraph(rl_inline(c, "SimHei", "SimHei", "7.8"), st_th) for c in header]]
            for row in body:
                padded = (row + [""] * ncols)[:ncols]
                data.append([Paragraph(rl_inline(c, "SimSun", "SimHei", "7.6"), st_td) for c in padded])

            def visual_width(s):
                s = clean_math_unicode(s)
                return sum(1.85 if ord(ch) > 127 else 1.0 for ch in s)

            weights = []
            for j in range(ncols):
                hw = visual_width(header[j])
                bw = max((visual_width(r[j]) if j < len(r) else 1.0) for r in body) if body else 1.0
                # Use capped visual width with a safe floor so compact numeric columns (e.g. "4.03×", "24,477") never wrap mid-number.
                weights.append(max(min(max(hw * 0.85, bw), 36.0), 8.2))
            tot_w = sum(weights)
            col_widths = [page_w * (w / tot_w) for w in weights]

            tbl = Table(data, colWidths=col_widths, repeatRows=1)
            # Authentic Booktabs Three-Line Table (no vertical lines, no colored fills!)
            tbl.setStyle(TableStyle([
                ("LINEABOVE", (0, 0), (-1, 0), 1.15, rule_black),
                ("LINEBELOW", (0, 0), (-1, 0), 0.55, rule_black),
                ("LINEBELOW", (0, -1), (-1, -1), 1.15, rule_black),
                ("VALIGN", (0, 0), (-1, -1), "MIDDLE"),
                ("LEFTPADDING", (0, 0), (-1, -1), 3.5),
                ("RIGHTPADDING", (0, 0), (-1, -1), 3.5),
                ("TOPPADDING", (0, 0), (-1, -1), 3.5),
                ("BOTTOMPADDING", (0, 0), (-1, -1), 3.5),
            ]))
            story.append(tbl)
            story.append(Spacer(1, 8))
        elif kind == "code":
            lang, code = blk[1], blk[2]
            if lang == "mermaid":
                fig_num += 1
                drawing = rl_vector_svg(ARCH_SVG, page_w, 66 * mm)
                cap = Paragraph(f"图 {fig_num}　系统总体分层架构与 SPV 核验交互图", st_fcap)
                story.append(KeepTogether([Spacer(1, 4), drawing, cap]))
            else:
                wrapped = []
                for ln in code.splitlines():
                    while len(ln) > 96:
                        wrapped.append(ln[:96])
                        ln = "  " + ln[96:]
                    wrapped.append(ln)
                # LaTeX lstlisting frame=tb style: crisp thin top & bottom rules on plain white
                code_tbl = Table([[Preformatted("\n".join(wrapped), st_code)]], colWidths=[page_w])
                code_tbl.setStyle(TableStyle([
                    ("LINEABOVE", (0, 0), (-1, 0), 0.8, rule_black),
                    ("LINEBELOW", (0, -1), (-1, -1), 0.8, rule_black),
                    ("LEFTPADDING", (0, 0), (-1, -1), 4),
                    ("RIGHTPADDING", (0, 0), (-1, -1), 4),
                    ("TOPPADDING", (0, 0), (-1, -1), 6),
                    ("BOTTOMPADDING", (0, 0), (-1, -1), 6),
                ]))
                story.append(Spacer(1, 4))
                story.append(code_tbl)
                story.append(Spacer(1, 8))
        elif kind == "image":
            alt, rel = blk[1], blk[2]
            fig_num += 1
            svg_path = os.path.join(DOCS_DIR, rel)
            drawing = rl_vector_svg(svg_path, page_w, 72 * mm)
            cap = Paragraph(f"图 {fig_num}　{rl_inline(alt)}", st_fcap)
            story.append(KeepTogether([Spacer(1, 4), drawing, cap]))

    def draw_page_number(canvas, doc):
        canvas.saveState()
        canvas.setFont("TimesRoman", 9)
        canvas.setFillColor(muted)
        canvas.drawCentredString(A4[0] / 2.0, 14 * mm, f"- {doc.page} -")
        canvas.restoreState()

    doc = SimpleDocTemplate(
        PDF_PATH,
        pagesize=A4,
        leftMargin=23 * mm,
        rightMargin=23 * mm,
        topMargin=22 * mm,
        bottomMargin=22 * mm,
        title="面向硬件友好与并行验证的轻量级区块链设计与实现",
    )
    doc.build(story, onFirstPage=draw_page_number, onLaterPages=draw_page_number)
    print(f"Exported Academic Vector PDF: {PDF_PATH} ({os.path.getsize(PDF_PATH):,} bytes)")


def set_booktabs_borders(table):
    """Apply authentic three-line academic table borders (top 1.25pt, header-bottom 0.5pt, bottom 1.25pt)."""
    tblPr = table._tbl.tblPr
    borders = OxmlElement("w:tblBorders")
    for side, val, sz in (
        ("top", "single", "10"),
        ("bottom", "single", "10"),
        ("left", "none", "0"),
        ("right", "none", "0"),
        ("insideH", "none", "0"),
        ("insideV", "none", "0"),
    ):
        el = OxmlElement(f"w:{side}")
        el.set(qn("w:val"), val)
        if sz != "0":
            el.set(qn("w:sz"), sz)
            el.set(qn("w:color"), "000000")
        borders.append(el)
    tblPr.append(borders)

    # Thin rule under header row
    for cell in table.rows[0].cells:
        tcPr = cell._tc.get_or_add_tcPr()
        tcB = OxmlElement("w:tcBorders")
        b = OxmlElement("w:bottom")
        b.set(qn("w:val"), "single")
        b.set(qn("w:sz"), "4")
        b.set(qn("w:color"), "000000")
        tcB.append(b)
        tcPr.append(tcB)


def set_run_font(r, east_asia, ascii_font, size_pt, bold=False):
    r.bold = bold
    r.font.size = Pt(size_pt)
    r.font.name = ascii_font
    r.font.color.rgb = RGBColor(0x11, 0x11, 0x11)
    rPr = r._r.get_or_add_rPr()
    rFonts = rPr.find(qn("w:rFonts"))
    if rFonts is None:
        rFonts = OxmlElement("w:rFonts")
        rPr.insert(0, rFonts)
    rFonts.set(qn("w:eastAsia"), east_asia)
    rFonts.set(qn("w:ascii"), ascii_font)
    rFonts.set(qn("w:hAnsi"), ascii_font)


def add_academic_runs(p, text, east_asia="宋体", ascii_font="Times New Roman", size_pt=10.5):
    text = clean_math_unicode(text)
    tokens = re.split(r"(\*\*[^*]+\*\*|`[^`]+`)", text)
    for tok in tokens:
        if not tok:
            continue
        if tok.startswith("**") and tok.endswith("**"):
            r = p.add_run(tok[2:-2])
            set_run_font(r, "黑体", ascii_font, size_pt, bold=True)
        elif tok.startswith("`") and tok.endswith("`"):
            inner = tok[1:-1]
            r = p.add_run(inner)
            if any(ord(ch) > 127 for ch in inner):
                set_run_font(r, east_asia, ascii_font, size_pt)
            else:
                set_run_font(r, east_asia, "Courier New", max(size_pt - 1, 8))
        else:
            r = p.add_run(tok)
            set_run_font(r, east_asia, ascii_font, size_pt)


def add_docx_vector_svg(doc, p, svg_path, fallback_png_path, width_inches, svg_counter):
    run = p.add_run()
    run.add_picture(fallback_png_path, width=Inches(width_inches))
    with open(svg_path, "rb") as f:
        svg_bytes = f.read()
    partname = PackURI(f"/word/media/vector_fig_{svg_counter}.svg")
    svg_part = Part(partname, "image/svg+xml", svg_bytes, doc.part.package)
    r_id = doc.part.relate_to(svg_part, RT.IMAGE)
    blips = run._r.xpath(".//*[local-name()='blip']")
    if blips:
        blip = blips[0]
        ext_lst = blip.find(qn("a:extLst"))
        if ext_lst is None:
            ext_lst = OxmlElement("a:extLst")
            blip.append(ext_lst)
        ext_xml = (
            '<a:ext xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" '
            'uri="{96DAC541-7B7A-43D3-8B79-37D633B846F1}">'
            '<asvg:svgBlip xmlns:asvg="http://schemas.microsoft.com/office/drawing/2016/SVG/main" '
            'xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" '
            f'r:embed="{r_id}"/>'
            '</a:ext>'
        )
        ext_lst.append(parse_xml(ext_xml))


def export_docx(blocks, png_dir):
    doc = Document()
    for sec in doc.sections:
        sec.top_margin = Inches(0.95)
        sec.bottom_margin = Inches(0.95)
        sec.left_margin = Inches(0.95)
        sec.right_margin = Inches(0.95)

    svg_idx = 0
    fig_num = 0

    for blk in blocks:
        kind = blk[0]
        if kind == "heading":
            lvl, txt = blk[1], blk[2]
            p = doc.add_paragraph()
            p.paragraph_format.keep_with_next = True
            if lvl == 1:
                p.alignment = WD_ALIGN_PARAGRAPH.CENTER
                p.paragraph_format.space_after = Pt(8)
                r = p.add_run(clean_math_unicode(txt))
                set_run_font(r, "黑体", "Times New Roman", 16, bold=True)
            elif lvl == 2:
                p.paragraph_format.space_before = Pt(14)
                p.paragraph_format.space_after = Pt(6)
                r = p.add_run(clean_math_unicode(txt))
                set_run_font(r, "黑体", "Times New Roman", 12.5, bold=True)
            else:
                p.paragraph_format.space_before = Pt(10)
                p.paragraph_format.space_after = Pt(4)
                r = p.add_run(clean_math_unicode(txt))
                set_run_font(r, "黑体", "Times New Roman", 11, bold=True)
        elif kind == "author":
            p = doc.add_paragraph()
            p.alignment = WD_ALIGN_PARAGRAPH.CENTER
            p.paragraph_format.space_after = Pt(12)
            add_academic_runs(p, blk[1], "宋体", "Times New Roman", 10.5)
        elif kind == "abstract":
            p = doc.add_paragraph()
            p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
            p.paragraph_format.left_indent = Inches(0.2)
            p.paragraph_format.right_indent = Inches(0.2)
            p.paragraph_format.line_spacing = 1.4
            p.paragraph_format.space_after = Pt(6)
            add_academic_runs(p, blk[1], "楷体", "Times New Roman", 9.5)
        elif kind == "para":
            p = doc.add_paragraph()
            p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
            p.paragraph_format.first_line_indent = Pt(21)
            p.paragraph_format.line_spacing = 1.45
            p.paragraph_format.space_after = Pt(4)
            add_academic_runs(p, blk[1], "宋体", "Times New Roman", 10.5)
        elif kind == "list":
            ordered, items = blk[1], blk[2]
            for idx, (_, txt) in enumerate(items, 1):
                p = doc.add_paragraph()
                p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
                p.paragraph_format.left_indent = Inches(0.32)
                p.paragraph_format.first_line_indent = Inches(-0.18)
                p.paragraph_format.line_spacing = 1.4
                p.paragraph_format.space_after = Pt(3)
                prefix = f"{idx}) " if ordered else f"（{idx}）"
                r = p.add_run(prefix)
                set_run_font(r, "宋体", "Times New Roman", 10)
                add_academic_runs(p, txt, "宋体", "Times New Roman", 10)
        elif kind == "table_caption":
            p = doc.add_paragraph()
            p.alignment = WD_ALIGN_PARAGRAPH.CENTER
            p.paragraph_format.space_before = Pt(8)
            p.paragraph_format.space_after = Pt(3)
            p.paragraph_format.keep_with_next = True
            r = p.add_run(clean_math_unicode(blk[1]))
            set_run_font(r, "黑体", "Times New Roman", 9.5, bold=True)
        elif kind == "table":
            header, body = blk[1], blk[2]
            tbl = doc.add_table(rows=1 + len(body), cols=len(header))
            tbl.alignment = WD_TABLE_ALIGNMENT.CENTER
            set_booktabs_borders(tbl)
            for j, htxt in enumerate(header):
                p = tbl.rows[0].cells[j].paragraphs[0]
                p.paragraph_format.space_before = Pt(3)
                p.paragraph_format.space_after = Pt(3)
                r = p.add_run(clean_math_unicode(htxt))
                set_run_font(r, "黑体", "Times New Roman", 8.5, bold=True)
            for i, row in enumerate(body):
                for j, val in enumerate(row):
                    if j >= len(header):
                        continue
                    p = tbl.rows[i + 1].cells[j].paragraphs[0]
                    p.paragraph_format.space_before = Pt(2)
                    p.paragraph_format.space_after = Pt(2)
                    add_academic_runs(p, val, "宋体", "Times New Roman", 8.5)
            doc.add_paragraph().paragraph_format.space_after = Pt(4)
        elif kind == "code":
            lang, code = blk[1], blk[2]
            if lang == "mermaid":
                svg_idx += 1
                fig_num += 1
                p = doc.add_paragraph()
                p.alignment = WD_ALIGN_PARAGRAPH.CENTER
                p.paragraph_format.keep_with_next = True
                add_docx_vector_svg(doc, p, ARCH_SVG, os.path.join(png_dir, "fig0_architecture.png"), 6.1, svg_idx)
                cap = doc.add_paragraph()
                cap.alignment = WD_ALIGN_PARAGRAPH.CENTER
                cap.paragraph_format.space_after = Pt(8)
                r = cap.add_run(f"图 {fig_num}　系统总体分层架构与 SPV 核验交互图")
                set_run_font(r, "宋体", "Times New Roman", 9.0)
            else:
                p = doc.add_paragraph()
                p.paragraph_format.left_indent = Inches(0.1)
                p.paragraph_format.space_before = Pt(4)
                p.paragraph_format.space_after = Pt(6)
                r = p.add_run(code)
                set_run_font(r, "宋体", "Courier New", 7.5)
        elif kind == "image":
            alt, rel = blk[1], blk[2]
            svg_path = os.path.join(DOCS_DIR, rel)
            stem = os.path.splitext(os.path.basename(svg_path))[0]
            fallback_png = os.path.join(png_dir, stem + ".png")
            svg_idx += 1
            fig_num += 1
            p = doc.add_paragraph()
            p.alignment = WD_ALIGN_PARAGRAPH.CENTER
            p.paragraph_format.keep_with_next = True
            add_docx_vector_svg(doc, p, svg_path, fallback_png, 6.1, svg_idx)
            cap = doc.add_paragraph()
            cap.alignment = WD_ALIGN_PARAGRAPH.CENTER
            cap.paragraph_format.space_after = Pt(8)
            r = cap.add_run(f"图 {fig_num}　{clean_math_unicode(alt)}")
            set_run_font(r, "宋体", "Times New Roman", 9.0)

    doc.save(DOCX_PATH)
    print(f"Exported Academic Vector-SVG DOCX: {DOCX_PATH} ({os.path.getsize(DOCX_PATH):,} bytes)")


def compile_latex_pdf():
    """Compile docs/REPORT.tex with xelatex (2 passes for cross-references) into docs/REPORT.pdf."""
    tex_path = os.path.join(DOCS_DIR, "REPORT.tex")
    if not os.path.exists(tex_path) or shutil.which("xelatex") is None:
        return False
    for pass_num in (1, 2):
        res = subprocess.run(
            ["xelatex", "-interaction=nonstopmode", "-halt-on-error", "REPORT.tex"],
            cwd=DOCS_DIR,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=90,
        )
        if res.returncode != 0:
            raise RuntimeError(f"xelatex pass {pass_num} failed:\n{res.stdout[-1200:]}")
    for ext in (".aux", ".log", ".out", ".toc"):
        aux = os.path.join(DOCS_DIR, "REPORT" + ext)
        if os.path.exists(aux):
            os.remove(aux)
    print(f"Compiled LaTeX Vector PDF: {PDF_PATH} ({os.path.getsize(PDF_PATH):,} bytes)")
    return True


def main():
    tmp_png_dir = tempfile.mkdtemp(prefix="campus_chain_docx_png_")
    try:
        generate_arch_svg(tmp_png_dir)
        bench_json = os.path.join(REPO_ROOT, "data", "bench_results.json")
        plot_script = os.path.join(REPO_ROOT, "scripts", "plot_charts.py")
        if os.path.exists(bench_json) and os.path.exists(plot_script):
            subprocess.run([sys.executable, plot_script, bench_json, FIG_DIR, tmp_png_dir], check=True)
        with open(MD_PATH, "r", encoding="utf-8") as f:
            md_text = f.read()
        blocks = parse_blocks(md_text)
        if not compile_latex_pdf():
            export_pdf(blocks)
        export_docx(blocks, tmp_png_dir)
    finally:
        shutil.rmtree(tmp_png_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
