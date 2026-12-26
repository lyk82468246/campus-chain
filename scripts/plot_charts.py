import json
import os
import sys
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np

# Classic IEEE / CCF Chinese academic paper styling designed at EXACT 1:1 LaTeX
# print width (6.30 in = 16.0 cm on A4 with 2.5 cm margins) so every font renders
# at its true physical point size (7.2pt-9.0pt) with zero downscaling blur or waste.
plt.rcParams.update({
    "font.sans-serif": ["SimSun", "Times New Roman", "DejaVu Sans"],
    "axes.unicode_minus": False,
    "svg.fonttype": "path",
    "pdf.fonttype": 42,
    "figure.dpi": 300,
    "savefig.dpi": 300,
    "axes.linewidth": 0.7,
    "axes.edgecolor": "#222222",
    "axes.grid": True,
    "grid.color": "#BDBDBD",
    "grid.alpha": 0.45,
    "grid.linestyle": ":",
    "grid.linewidth": 0.55,
    "xtick.direction": "in",
    "ytick.direction": "in",
    "xtick.major.width": 0.65,
    "ytick.major.width": 0.65,
    "xtick.labelsize": 7.8,
    "ytick.labelsize": 7.8,
    "font.size": 8.0,
    "axes.titlesize": 8.8,
    "axes.labelsize": 8.3,
})

# Restrained academic palette (prints cleanly in both color and grayscale)
C_INK   = "#1A1A1A"
C_STEEL = "#2B4C7E"
C_BRICK = "#9E3B33"
C_PINE  = "#2E6F64"
C_SLATE = "#7A8288"
C_LIGHT = "#C5CBD0"
C_OCHRE = "#B07D2B"


def save_all(fig, out_dir, stem, png_dir=None):
    fig.savefig(os.path.join(out_dir, stem + ".svg"), format="svg", bbox_inches="tight", pad_inches=0.04)
    fig.savefig(os.path.join(out_dir, stem + ".pdf"), format="pdf", bbox_inches="tight", pad_inches=0.04)
    if png_dir:
        fig.savefig(os.path.join(png_dir, stem + ".png"), format="png", dpi=220, bbox_inches="tight", pad_inches=0.04)
    plt.close(fig)


def plot_pow(data, out_dir, png_dir=None):
    pts = data["pow"]
    labels = [
        "JSON\n1核",
        "116B\n1核",
        "Mid\n1核",
        "SPMD\n2核",
        "SPMD\n4核",
        "SPMD\n8线程",
    ][:len(pts)]
    rates = [p["throughput_mhs"] for p in pts]
    speedups = [p["speedup_vs_json"] for p in pts]
    colors = [C_LIGHT, C_SLATE, C_PINE, C_STEEL, C_STEEL, C_BRICK][:len(pts)]
    hatches = ["", "//", "", "", "", ""][:len(pts)]

    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(6.30, 2.55), gridspec_kw={"width_ratios": [1.18, 1.0]})
    x = np.arange(len(pts))
    bars = ax1.bar(x, rates, color=colors, width=0.56, edgecolor=C_INK, linewidth=0.6)
    for b, h in zip(bars, hatches):
        if h:
            b.set_hatch(h)
    ax1.set_xticks(x)
    ax1.set_xticklabels(labels, fontsize=7.4)
    ax1.set_ylabel("吞吐率 (MH/s)")
    ax1.set_title("(a) 编码与 Midstate 吞吐消融", pad=5)
    ax1.set_ylim(0, max(rates) * 1.28)
    for bar, r, sp in zip(bars, rates, speedups):
        ax1.text(bar.get_x() + bar.get_width() / 2, r + max(rates) * 0.025,
                 f"{r:.1f}\n({sp:.1f}×)" if r >= 1 else f"{r:.2f}\n(1×)",
                 ha="center", va="bottom", fontsize=6.9, color=C_INK)

    mc_pts = [p for p in pts if "Midstate" in p["label"]]
    cores = [p["cores"] for p in mc_pts]
    base_mid = mc_pts[0]["throughput_mhs"]
    actual_sp = [p["throughput_mhs"] / base_mid for p in mc_pts]

    ax2.plot(cores, cores, "--", color=C_SLATE, label="理想线性", linewidth=1.0)
    ax2.plot(cores, actual_sp, "s-", color=C_STEEL, linewidth=1.5, markersize=4.8,
             markerfacecolor="white", markeredgewidth=1.2, label="实测 SPMD")
    for c, sp in zip(cores, actual_sp):
        if c == 1:
            xy = (14, -9)
        elif c == 2:
            xy = (14, -9)
        elif c == 4:
            xy = (10, -11)
        else:
            xy = (-8, -12)
        ax2.annotate(f"{sp:.2f}×", (c, sp), textcoords="offset points", xytext=xy,
                     ha="center", fontsize=7.4, color=C_INK)
    ax2.set_xticks(cores)
    ax2.set_xlim(0.3, 8.8)
    ax2.set_xlabel("并发 Worker 数")
    ax2.set_ylabel("相对单核加速比")
    ax2.set_title("(b) 多核扩展性 (4核/8线程)", pad=5)
    ax2.set_ylim(0, max(cores) * 1.12)
    ax2.legend(frameon=True, facecolor="white", edgecolor="#CCCCCC", loc="upper left", fontsize=7.5, handlelength=1.8)

    fig.tight_layout(pad=0.4, w_pad=1.1)
    save_all(fig, out_dir, "fig1_pow_ablation", png_dir)


def plot_amdahl(data, out_dir, png_dir=None):
    pts = data["amdahl_smt_ablation"]
    labels = [
        "单核顺序基线\n(串行 SMT, 1核)",
        "并行验签 + Block-STM\n(串行 SMT, 8线程)",
        "并行验签 + Block-STM\n+ 8路并行 CoW SMT",
    ]
    sig = np.array([p["sig_ms"] for p in pts])
    exe = np.array([p["exec_ms"] for p in pts])
    smt = np.array([p["smt_ms"] for p in pts])
    tot = np.array([p["total_ms"] for p in pts])
    sp = [p["speedup"] for p in pts]

    fig, ax = plt.subplots(figsize=(5.80, 2.35))
    x = np.arange(len(pts))
    w = 0.42
    ax.bar(x, sig, width=w, label="Stage 1: ECDSA 验签", color=C_STEEL, edgecolor=C_INK, linewidth=0.6)
    ax.bar(x, exe, width=w, bottom=sig, label="Stage 2: 交易执行", color=C_OCHRE, edgecolor=C_INK, linewidth=0.6)
    ax.bar(x, smt, width=w, bottom=sig + exe, label="Stage 3: 256层 SMT 提交", color=C_BRICK, edgecolor=C_INK, linewidth=0.6, hatch="//")

    for i in range(len(pts)):
        ax.text(x[i], tot[i] + max(tot) * 0.025,
                f"{tot[i]:.1f} ms ({sp[i]:.2f}×)",
                ha="center", va="bottom", fontsize=8.0, color=C_INK)
        if smt[i] > 12:
            ax.text(x[i], sig[i] + exe[i] + smt[i] / 2,
                    f"SMT {smt[i]:.1f}", ha="center", va="center",
                    fontsize=7.4, color="white",
                    bbox=dict(boxstyle="square,pad=0.12", fc=C_BRICK, ec="none", alpha=0.88))
        elif smt[i] > 6:
            ax.text(x[i] + w / 2 + 0.05, sig[i] + exe[i] + smt[i] / 2,
                    f"SMT {smt[i]:.1f}", ha="left", va="center", fontsize=7.2, color=C_BRICK)
        if sig[i] > 14:
            ax.text(x[i], sig[i] / 2, f"Sig {sig[i]:.1f}", ha="center", va="center",
                    fontsize=7.4, color="white")
        elif sig[i] > 8:
            ax.text(x[i], sig[i] / 2, f"{sig[i]:.1f}", ha="center", va="center",
                    fontsize=7.0, color="white")

    ax.set_xticks(x)
    ax.set_xticklabels(labels, fontsize=7.8)
    ax.set_ylabel("区块验证耗时 (ms)")
    ax.set_ylim(0, max(tot) * 1.24)
    ax.set_xlim(-0.48, 2.65)
    ax.legend(frameon=True, facecolor="white", edgecolor="#CCCCCC", loc="upper right", fontsize=7.6)

    fig.tight_layout(pad=0.35)
    save_all(fig, out_dir, "fig2_amdahl_pipeline", png_dir)


def plot_three_way(data, out_dir, png_dir=None):
    pts = data["three_way_exec"]
    workloads = ["Low (0% Disjoint)", "Medium (40% Hot-8)", "High (90% Hot-4)"]
    wl_labels = ["无冲突\n(账户互斥)", "中冲突\n(40% 热点-8)", "高冲突\n(90% 热点-4)"]

    def get_pt(wl, mode, workers):
        for p in pts:
            if p["workload"] == wl and p["mode"] == mode and p["workers"] == workers:
                return p
        return None

    max_w = max(p["workers"] for p in pts)
    seq_tot = [get_pt(w, "sequential", 1)["total_ms"] for w in workloads]
    dag_tot = [get_pt(w, "static-dag", max_w)["total_ms"] for w in workloads]
    stm_tot = [get_pt(w, "block-stm", max_w)["total_ms"] for w in workloads]

    dag_sp = [get_pt(w, "static-dag", max_w)["speedup"] for w in workloads]
    stm_sp = [get_pt(w, "block-stm", max_w)["speedup"] for w in workloads]

    dag_waves = [get_pt(w, "static-dag", max_w)["dag_waves"] for w in workloads]
    stm_aborts = [get_pt(w, "block-stm", max_w)["raw_aborts"] for w in workloads]

    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(6.30, 2.65), gridspec_kw={"width_ratios": [1.08, 1.0]})
    x = np.arange(len(workloads))
    bw = 0.25

    ax1.bar(x - bw, seq_tot, width=bw, label="Sequential (1核)", color=C_LIGHT, edgecolor=C_INK, linewidth=0.6)
    ax1.bar(x,      dag_tot, width=bw, label=f"Static DAG ({max_w}T)", color=C_PINE, edgecolor=C_INK, linewidth=0.6)
    ax1.bar(x + bw, stm_tot, width=bw, label=f"Block-STM ({max_w}T)", color=C_STEEL, edgecolor=C_INK, linewidth=0.6, hatch="//")

    for i in range(len(workloads)):
        ax1.text(x[i] - bw, seq_tot[i] + 1.5, f"{seq_tot[i]:.1f}", ha="center", va="bottom", fontsize=6.9)
        ax1.text(x[i] + 0.00, dag_tot[i] + 1.8, f"{dag_tot[i]:.1f}\n{dag_sp[i]:.1f}×", ha="center", va="bottom", fontsize=5.9, color=C_PINE)
        ax1.text(x[i] + bw + 0.07, stm_tot[i] + 1.8, f"{stm_tot[i]:.1f}\n{stm_sp[i]:.1f}×", ha="center", va="bottom", fontsize=5.9, color=C_STEEL)
    ax1.set_xlim(-0.52, len(workloads) - 0.38)

    ax1.set_xticks(x)
    ax1.set_xticklabels(wl_labels, fontsize=7.5)
    ax1.set_ylabel("整块验证耗时 (ms)")
    ax1.set_title("(a) 三方引擎验证延迟与加速", pad=5)
    ax1.set_ylim(0, max(seq_tot) * 1.28)
    ax1.legend(frameon=True, facecolor="white", edgecolor="#CCCCCC", loc="upper right", fontsize=7.1, handlelength=1.4)

    bw2 = 0.32
    ax2.bar(x - bw2 / 2, dag_waves, width=bw2, label="Static DAG 波次数 D", color=C_PINE, edgecolor=C_INK, linewidth=0.6)
    ax2.bar(x + bw2 / 2, stm_aborts, width=bw2, label=f"Block-STM RAW 回滚", color=C_BRICK, edgecolor=C_INK, linewidth=0.6, hatch="//")
    for i in range(len(workloads)):
        ax2.text(x[i] - bw2 / 2, dag_waves[i] + 18, f"D={dag_waves[i]}", ha="center", va="bottom", fontsize=7.2)
        ax2.text(x[i] + bw2 / 2, stm_aborts[i] + 18, f"{stm_aborts[i]}", ha="center", va="bottom", fontsize=7.2)

    ax2.set_xticks(x)
    ax2.set_xticklabels(wl_labels, fontsize=7.5)
    ax2.set_ylabel("冲突开销计数（次）")
    ax2.set_title("(b) 静态波次退化与动态回滚", pad=5)
    ax2.set_ylim(0, max(max(stm_aborts), max(dag_waves)) * 1.24)
    ax2.legend(frameon=True, facecolor="white", edgecolor="#CCCCCC", loc="upper left", fontsize=7.1, handlelength=1.4)

    fig.tight_layout(pad=0.4, w_pad=1.0)
    save_all(fig, out_dir, "fig3_three_way_exec", png_dir)


def plot_spv(data, out_dir, png_dir=None):
    spv = data["spv"]
    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(6.30, 2.50), gridspec_kw={"width_ratios": [0.92, 1.22]})

    labels1 = [f"完整链\n({spv['blocks']}块×{spv['txs_per_block']+1}笔)", f"SPV 区块头\n({spv['blocks']}×116B)"]
    vals1 = [spv["full_chain_bytes"], spv["spv_header_bytes"]]
    ax1.bar([0, 1], vals1, width=0.46, color=[C_LIGHT, C_STEEL], edgecolor=C_INK, linewidth=0.6)
    ax1.set_yscale("log")
    ax1.set_xticks([0, 1])
    ax1.set_xticklabels(labels1, fontsize=7.6)
    ax1.set_ylabel("同步流量 (Bytes, 对数)")
    ax1.set_title("(a) 轻节点同步带宽对比", pad=5)
    ax1.set_ylim(400, max(vals1) * 7.0)
    ax1.text(0, vals1[0] * 1.22, f"{vals1[0]:,} B\n(1.0×)", ha="center", va="bottom", fontsize=7.4)
    ratio = vals1[0] / vals1[1]
    ax1.text(1, vals1[1] * 1.22, f"{vals1[1]:,} B\n(1/{ratio:.1f}, 省{spv['bandwidth_saved_pct']:.1f}%)",
             ha="center", va="bottom", fontsize=7.2)

    labels2 = ["朴素256层\nSMT", "位图SMT\n存在证明", "位图SMT\n不存在证明", "Merkle\n交易证明"]
    vals2 = [spv["naive_smt_proof_bytes"], spv["compact_smt_inc_bytes"], spv["compact_smt_non_bytes"], spv["merkle_proof_bytes"]]
    cols2 = [C_LIGHT, C_STEEL, C_PINE, C_OCHRE]
    x2 = np.arange(len(vals2))
    ax2.bar(x2, vals2, width=0.50, color=cols2, edgecolor=C_INK, linewidth=0.6)
    ax2.set_yscale("log")
    ax2.set_xticks(x2)
    ax2.set_xticklabels(labels2, fontsize=7.3)
    ax2.set_ylabel("证明体积 (Bytes, 对数)")
    ax2.set_title(f"(b) 密码学证明压缩 ({spv['accounts']} 账户)", pad=5)
    ax2.set_ylim(60, max(vals2) * 6.5)
    for i, v in enumerate(vals2):
        note = f"\n(1/{vals2[0]/v:.1f})" if i in (1, 2) else ""
        ax2.text(i, v * 1.22, f"{v} B{note}", ha="center", va="bottom", fontsize=7.2)

    fig.tight_layout(pad=0.4, w_pad=1.0)
    save_all(fig, out_dir, "fig4_spv_footprint", png_dir)


def plot_hardware(data, out_dir, png_dir=None):
    hw = data.get("hardware_friendliness")
    if not hw:
        return
    fig, (ax1, ax2, ax3) = plt.subplots(1, 3, figsize=(6.30, 2.45), gridspec_kw={"width_ratios": [1.18, 1.0, 0.96]})

    dec = hw["block_decode_500tx"]
    d_labels = ["JSON", "Go Gob", "定长168B"]
    d_lat = [p["latency_us"] for p in dec]
    d_allocs = [p["allocs"] for p in dec]
    x1 = np.arange(len(dec))
    ax1.bar(x1, d_lat, width=0.52, color=[C_LIGHT, C_SLATE, C_STEEL], edgecolor=C_INK, linewidth=0.6)
    ax1.set_yscale("log")
    ax1.set_xticks(x1)
    ax1.set_xticklabels(d_labels, fontsize=7.5)
    ax1.set_ylabel("解码延迟 (μs, 对数)")
    ax1.set_title("(a) 501交易块解码", pad=5)
    ax1.set_ylim(max(5, min(d_lat) * 0.35), max(d_lat) * 8.5)
    for i, (lat, al) in enumerate(zip(d_lat, d_allocs)):
        txt = f"{lat:.0f}μs\n{al}次" if i < 2 else f"{lat:.0f}μs\n1次({d_lat[0]/lat:.0f}×)"
        ax1.text(i, lat * 1.25, txt, ha="center", va="bottom", fontsize=6.7)

    cow = hw["cow_smt_10k"]
    c_labels = ["全树克隆", "CoW SMT"]
    c_lat = [cow["full_clone_us"], cow["cow_us"]]
    c_kb = [cow["full_clone_kb"], cow["cow_kb"]]
    ax2.bar([0, 1], c_lat, width=0.46, color=[C_BRICK, C_PINE], edgecolor=C_INK, linewidth=0.6)
    ax2.set_yscale("log")
    ax2.set_xticks([0, 1])
    ax2.set_xticklabels(c_labels, fontsize=7.5)
    ax2.set_ylabel("提交延迟 (μs, 对数)")
    ax2.set_title("(b) 万级账户提交", pad=5)
    ax2.set_ylim(80, max(c_lat) * 8.5)
    ax2.set_xlim(-0.58, 1.72)
    ax2.text(0, c_lat[0] * 1.22, f"{c_lat[0]:.0f}μs\n{c_kb[0]:.0f}KiB", ha="center", va="bottom", fontsize=6.6)
    ax2.text(1.03, c_lat[1] * 1.22, f"{c_lat[1]:.0f}μs ({c_lat[0]/c_lat[1]:.1f}×)\n{c_kb[1]:.1f}KiB (1/{c_kb[0]/c_kb[1]:.0f})",
             ha="center", va="bottom", fontsize=6.3)

    cmp = hw["compact_block_500tx"]
    b_labels = ["完整块", "致密块"]
    b_vals = [cmp["full_block_bytes"], cmp["compact_bytes"]]
    ax3.bar([0, 1], b_vals, width=0.46, color=[C_LIGHT, C_STEEL], edgecolor=C_INK, linewidth=0.6)
    ax3.set_yscale("log")
    ax3.set_xticks([0, 1])
    ax3.set_xticklabels(b_labels, fontsize=7.5)
    ax3.set_ylabel("广播流量 (B, 对数)")
    ax3.set_title("(c) BIP-152 广播", pad=5)
    ax3.set_ylim(800, max(b_vals) * 8.5)
    ax3.set_xlim(-0.58, 1.72)
    ax3.text(0, b_vals[0] * 1.22, f"{b_vals[0]/1024:.1f}KiB\n(1.0×)", ha="center", va="bottom", fontsize=6.7)
    ax3.text(1.03, b_vals[1] * 1.22, f"{b_vals[1]/1024:.1f}KiB\n(省{cmp['saved_pct']:.1f}%)",
             ha="center", va="bottom", fontsize=6.5)

    fig.tight_layout(pad=0.35, w_pad=0.85)
    save_all(fig, out_dir, "fig5_hardware_friendly", png_dir)


def main():
    json_path = sys.argv[1]
    out_dir = sys.argv[2]
    png_dir = sys.argv[3] if len(sys.argv) > 3 else None
    os.makedirs(out_dir, exist_ok=True)
    if png_dir:
        os.makedirs(png_dir, exist_ok=True)
    with open(json_path, "r", encoding="utf-8") as f:
        data = json.load(f)
    plot_pow(data, out_dir, png_dir)
    plot_amdahl(data, out_dir, png_dir)
    plot_three_way(data, out_dir, png_dir)
    plot_spv(data, out_dir, png_dir)
    plot_hardware(data, out_dir, png_dir)
    print(f"Generated 5 academic vector SVG charts in {out_dir}")


if __name__ == "__main__":
    main()
