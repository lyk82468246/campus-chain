import json
import os
import sys
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np

# Publication-grade styling (clean academic palette, crisp sans-serif + Chinese support)
plt.rcParams.update({
    "font.sans-serif": ["Microsoft YaHei", "SimHei", "DejaVu Sans"],
    "axes.unicode_minus": False,
    "svg.fonttype": "path",
    "figure.dpi": 300,
    "savefig.dpi": 300,
    "axes.spines.top": False,
    "axes.spines.right": False,
    "axes.grid": True,
    "grid.alpha": 0.25,
    "grid.linestyle": "--",
    "font.size": 10,
    "axes.titlesize": 11.5,
    "axes.titleweight": "bold",
    "axes.labelsize": 10,
})

PALETTE = {
    "navy":   "#1B365D",
    "blue":   "#2E86AB",
    "teal":   "#00A896",
    "amber":  "#F18F01",
    "coral":  "#C73E1D",
    "slate":  "#6C757D",
    "purple": "#5C4D7D",
}

def plot_pow(data, out_dir, png_dir=None):
    pts = data["pow"]
    labels = [
        "JSON\n(1 核)",
        "116B 二进制\n(1 核)",
        "Midstate\n(1 核)",
        "Midstate\n+SPMD(2核)",
        "Midstate\n+SPMD(4核)",
        "Midstate\n+SPMD(8线程)",
    ][:len(pts)]
    rates = [p["throughput_mhs"] for p in pts]
    speedups = [p["speedup_vs_json"] for p in pts]
    colors = [PALETTE["slate"], PALETTE["blue"], PALETTE["teal"],
              PALETTE["navy"], PALETTE["navy"], PALETTE["coral"]][:len(pts)]

    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(11.5, 4.3))
    x = np.arange(len(pts))
    bars = ax1.bar(x, rates, color=colors, width=0.58, edgecolor="white", linewidth=0.8)
    ax1.set_xticks(x)
    ax1.set_xticklabels(labels, fontsize=8.5)
    ax1.set_ylabel("哈希吞吐率 (MH/s)")
    ax1.set_title("(a) 区块头编码、Midstate 与多核 SPMD 吞吐消融")
    ax1.set_ylim(0, max(rates) * 1.18)
    for bar, r, sp in zip(bars, rates, speedups):
        ax1.text(bar.get_x() + bar.get_width()/2, r + max(rates)*0.025,
                 f"{r:.2f} MH/s\n({sp:.1f}x)", ha="center", va="bottom", fontsize=8, fontweight="bold")

    # Right panel: Multi-core scaling vs 1-core Midstate
    mc_pts = [p for p in pts if "Midstate" in p["label"]]
    cores = [p["cores"] for p in mc_pts]
    base_mid = mc_pts[0]["throughput_mhs"]
    actual_sp = [p["throughput_mhs"] / base_mid for p in mc_pts]

    ax2.plot(cores, cores, "--", color=PALETTE["slate"], label="理想线性加速 (Ideal)", linewidth=1.4)
    ax2.plot(cores, actual_sp, "o-", color=PALETTE["coral"], linewidth=2.3, markersize=7,
             label="实测 SPMD 加速比 (4 物理核 / 8 逻辑线程)")
    for c, sp in zip(cores, actual_sp):
        ax2.annotate(f"{sp:.2f}x", (c, sp), textcoords="offset points", xytext=(0, 8),
                     ha="center", fontsize=8.8, fontweight="bold", color=PALETTE["coral"])
    ax2.set_xticks(cores)
    ax2.set_xlabel("并发 Worker 数")
    ax2.set_ylabel("相对单核 Midstate 加速比")
    ax2.set_title("(b) 64B Cache-Line 对齐多核 SPMD 扩展性")
    ax2.set_ylim(0, max(cores) * 1.1)
    ax2.legend(frameon=False, loc="upper left", fontsize=8.8)

    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, "fig1_pow_ablation.svg"), format="svg", bbox_inches="tight")
    if png_dir:
        fig.savefig(os.path.join(png_dir, "fig1_pow_ablation.png"), format="png", dpi=200, bbox_inches="tight")
    plt.close(fig)


def plot_amdahl(data, out_dir, png_dir=None):
    pts = data["amdahl_smt_ablation"]
    labels = [
        "单核顺序基线\n(串行 SMT, 1c)",
        "并行验签 + Block-STM\n(串行 SMT, 8w)\n[Amdahl 瓶颈]",
        "并行验签 + Block-STM\n+ 8路并行 SMT (8w)\n[瓶颈消除]",
    ]
    sig = np.array([p["sig_ms"] for p in pts])
    exe = np.array([p["exec_ms"] for p in pts])
    smt = np.array([p["smt_ms"] for p in pts])
    tot = np.array([p["total_ms"] for p in pts])
    sp = [p["speedup"] for p in pts]

    fig, ax = plt.subplots(figsize=(8.6, 4.4))
    x = np.arange(len(pts))
    w = 0.46
    ax.bar(x, sig, width=w, label="Stage 1: ECDSA 验签", color=PALETTE["blue"])
    ax.bar(x, exe, width=w, bottom=sig, label="Stage 2: Block-STM 执行", color=PALETTE["amber"])
    ax.bar(x, smt, width=w, bottom=sig+exe, label="Stage 3: 256层 SMT 状态提交", color=PALETTE["coral"])

    for i in range(len(pts)):
        ax.text(x[i], tot[i] + max(tot)*0.025,
                f"总计 {tot[i]:.1f} ms ({sp[i]:.2f}x)",
                ha="center", va="bottom", fontsize=9.5, fontweight="bold", color=PALETTE["navy"])
        if smt[i] > 6:
            ax.text(x[i], sig[i] + exe[i] + smt[i]/2,
                    f"SMT\n{smt[i]:.1f} ms", ha="center", va="center",
                    fontsize=8.2, color="white", fontweight="bold")
        if sig[i] > 8:
            ax.text(x[i], sig[i]/2, f"Sig\n{sig[i]:.1f} ms", ha="center", va="center",
                    fontsize=8.2, color="white", fontweight="bold")

    ax.set_xticks(x)
    ax.set_xticklabels(labels, fontsize=9)
    ax.set_ylabel("区块验证阶段耗时 (ms, 500 Txs / 1000 Accounts)")
    ax.set_title("四级验证流水线剖析：Amdahl 串行 SMT 瓶颈定位与 8 路前缀并行优化")
    ax.set_ylim(0, max(tot) * 1.22)
    ax.legend(frameon=False, loc="upper right", fontsize=9)

    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, "fig2_amdahl_pipeline.svg"), format="svg", bbox_inches="tight")
    if png_dir:
        fig.savefig(os.path.join(png_dir, "fig2_amdahl_pipeline.png"), format="png", dpi=200, bbox_inches="tight")
    plt.close(fig)


def plot_three_way(data, out_dir, png_dir=None):
    pts = data["three_way_exec"]
    workloads = ["Low (0% Disjoint)", "Medium (40% Hot-8)", "High (90% Hot-4)"]
    wl_labels = ["低冲突\n(0% 互斥)", "中冲突\n(40% 热点-8)", "高冲突\n(90% 热点-4)"]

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

    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(11.8, 4.5))
    x = np.arange(len(workloads))
    bw = 0.25

    b1 = ax1.bar(x - bw, seq_tot, width=bw, label="Sequential (1 核顺序基线)", color=PALETTE["slate"])
    b2 = ax1.bar(x,      dag_tot, width=bw, label=f"Static DAG 静态调度 ({max_w} 线程)", color=PALETTE["teal"])
    b3 = ax1.bar(x + bw, stm_tot, width=bw, label=f"Block-STM 动态投机 ({max_w} 线程)", color=PALETTE["amber"])

    for i in range(len(workloads)):
        ax1.text(x[i] - bw, seq_tot[i] + 1.2, f"{seq_tot[i]:.1f}", ha="center", va="bottom", fontsize=8)
        ax1.text(x[i],      dag_tot[i] + 1.2, f"{dag_tot[i]:.1f}\n({dag_sp[i]:.2f}x)",
                 ha="center", va="bottom", fontsize=7.8, fontweight="bold", color=PALETTE["teal"])
        ax1.text(x[i] + bw, stm_tot[i] + 1.2, f"{stm_tot[i]:.1f}\n({stm_sp[i]:.2f}x)",
                 ha="center", va="bottom", fontsize=7.8, fontweight="bold", color="#B86B00")

    ax1.set_xticks(x)
    ax1.set_xticklabels(wl_labels, fontsize=9)
    ax1.set_ylabel("500 笔交易整块验证耗时 (ms, 越低越好)")
    ax1.set_title("(a) 三方执行引擎端到端延迟与加速比对比")
    ax1.set_ylim(0, max(seq_tot) * 1.24)
    ax1.legend(frameon=False, loc="upper right", fontsize=8.5)

    # Right panel: Static DAG Critical-Path Depth D vs Block-STM RAW Aborts
    bw2 = 0.32
    ax2.bar(x - bw2/2, dag_waves, width=bw2, label="Static DAG 关键路径深度 D (串行波次数)", color=PALETTE["teal"])
    ax2.bar(x + bw2/2, stm_aborts, width=bw2, label=f"Block-STM RAW 冒险回滚次数 ({max_w} 线程)", color=PALETTE["coral"])
    for i in range(len(workloads)):
        ax2.text(x[i] - bw2/2, dag_waves[i] + 15, f"D={dag_waves[i]}", ha="center", va="bottom",
                 fontsize=8.5, fontweight="bold", color=PALETTE["teal"])
        ax2.text(x[i] + bw2/2, stm_aborts[i] + 15, f"{stm_aborts[i]}", ha="center", va="bottom",
                 fontsize=8.5, fontweight="bold", color=PALETTE["coral"])

    ax2.set_xticks(x)
    ax2.set_xticklabels(wl_labels, fontsize=9)
    ax2.set_ylabel("冲突代价指标（波次数 / 回滚次数）")
    ax2.set_title("(b) 静态关键路径退化 vs 动态投机 RAW 冒险回滚")
    ax2.set_ylim(0, max(max(stm_aborts), max(dag_waves)) * 1.22)
    ax2.legend(frameon=False, loc="upper left", fontsize=8.5)

    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, "fig3_three_way_exec.svg"), format="svg", bbox_inches="tight")
    if png_dir:
        fig.savefig(os.path.join(png_dir, "fig3_three_way_exec.png"), format="png", dpi=200, bbox_inches="tight")
    plt.close(fig)


def plot_spv(data, out_dir, png_dir=None):
    spv = data["spv"]
    fig, (ax1, ax2) = plt.subplots(1, 2, figsize=(11.2, 4.1))

    # Left: Full chain vs SPV header chain (log scale for dramatic contrast)
    labels1 = [f"完整链同步\n({spv['blocks']}块 x {spv['txs_per_block']}笔)", f"SPV 轻节点区块头\n({spv['blocks']} x 116B)"]
    vals1 = [spv["full_chain_bytes"], spv["spv_header_bytes"]]
    bars1 = ax1.bar([0, 1], vals1, width=0.45, color=[PALETTE["slate"], PALETTE["teal"]])
    ax1.set_yscale("log")
    ax1.set_xticks([0, 1])
    ax1.set_xticklabels(labels1, fontsize=9)
    ax1.set_ylabel("同步字节数 (Bytes, 对数坐标)")
    ax1.set_title("(a) 全节点 vs SPV 轻节点同步带宽对比")
    ax1.set_ylim(100, max(vals1) * 5)
    ax1.text(0, vals1[0] * 1.25, f"{vals1[0]:,} B\n(1.0x)", ha="center", va="bottom", fontsize=9, fontweight="bold")
    ratio = vals1[0] / vals1[1]
    ax1.text(1, vals1[1] * 1.25, f"{vals1[1]:,} B\n(缩减 {ratio:.1f}x, 省 {spv['bandwidth_saved_pct']:.2f}%)",
             ha="center", va="bottom", fontsize=8.8, fontweight="bold", color=PALETTE["teal"])

    # Right: Naive SMT vs Bitmap-Compressed SMT Inclusion/Non-Inclusion & Merkle Proof
    labels2 = ["朴素 256 层\nSMT 证明", "位图压缩 SMT\n存在性证明", "位图压缩 SMT\n不存在性证明", "域分离 Merkle\n交易包含证明"]
    vals2 = [spv["naive_smt_proof_bytes"], spv["compact_smt_inc_bytes"], spv["compact_smt_non_bytes"], spv["merkle_proof_bytes"]]
    cols2 = [PALETTE["slate"], PALETTE["navy"], PALETTE["blue"], PALETTE["amber"]]
    x2 = np.arange(len(vals2))
    ax2.bar(x2, vals2, width=0.52, color=cols2)
    ax2.set_yscale("log")
    ax2.set_xticks(x2)
    ax2.set_xticklabels(labels2, fontsize=8.5)
    ax2.set_ylabel("单个密码学证明体积 (Bytes, 对数坐标)")
    ax2.set_title(f"(b) 密码学证明压缩效果 ({spv['accounts']} 个活跃账户)")
    ax2.set_ylim(50, max(vals2) * 4.5)
    for i, v in enumerate(vals2):
        note = ""
        if i in (1, 2):
            note = f"\n({vals2[0]/v:.1f}x 压缩)"
        ax2.text(i, v * 1.22, f"{v} B{note}", ha="center", va="bottom", fontsize=8.5, fontweight="bold")

    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, "fig4_spv_footprint.svg"), format="svg", bbox_inches="tight")
    if png_dir:
        fig.savefig(os.path.join(png_dir, "fig4_spv_footprint.png"), format="png", dpi=200, bbox_inches="tight")
    plt.close(fig)


def plot_hardware(data, out_dir, png_dir=None):
    hw = data.get("hardware_friendliness")
    if not hw:
        return
    fig, (ax1, ax2, ax3) = plt.subplots(1, 3, figsize=(13.2, 4.1))

    # (a) 500-Tx Block Decode Latency (log scale) + allocs annotation
    dec = hw["block_decode_500tx"]
    d_labels = ["JSON\n(教学常见)", "Go Gob\n(Jeiwan基线)", "定长 168B\n(本系统 v3)"]
    d_lat = [p["latency_us"] for p in dec]
    d_allocs = [p["allocs"] for p in dec]
    x1 = np.arange(len(dec))
    ax1.bar(x1, d_lat, width=0.52, color=[PALETTE["slate"], PALETTE["amber"], PALETTE["teal"]])
    ax1.set_yscale("log")
    ax1.set_xticks(x1)
    ax1.set_xticklabels(d_labels, fontsize=8.5)
    ax1.set_ylabel("500 交易块解码延迟 (us, 对数)")
    ax1.set_title("(a) 零状态机定长块解码对比")
    ax1.set_ylim(max(1, min(d_lat) * 0.3), max(d_lat) * 5.5)
    for i, (lat, al) in enumerate(zip(d_lat, d_allocs)):
        sp = f"\n({d_lat[0]/lat:.0f}x)" if i == 2 else ""
        ax1.text(i, lat * 1.25, f"{lat:.0f} us\n{al} allocs{sp}", ha="center", va="bottom",
                 fontsize=7.8, fontweight="bold", color=PALETTE["teal"] if i == 2 else "#1F2933")

    # (b) 10,000-account CoW Path-Copying SMT vs Full-Tree Clone
    cow = hw["cow_smt_10k"]
    c_labels = ["全树深拷贝\n(Full Clone)", "不可变 CoW\n路径复制 SMT"]
    c_lat = [cow["full_clone_us"], cow["cow_us"]]
    c_kb = [cow["full_clone_kb"], cow["cow_kb"]]
    ax2.bar([0, 1], c_lat, width=0.45, color=[PALETTE["coral"], PALETTE["navy"]])
    ax2.set_yscale("log")
    ax2.set_xticks([0, 1])
    ax2.set_xticklabels(c_labels, fontsize=8.5)
    ax2.set_ylabel("状态提交延迟 (us, 对数)")
    ax2.set_title(f"(b) 10,000 账户单块更新 ({cow['dirty_per_block']} 脏账户)")
    ax2.set_ylim(max(10, min(c_lat) * 0.3), max(c_lat) * 5.5)
    ax2.text(0, c_lat[0] * 1.25, f"{c_lat[0]:.0f} us\n{c_kb[0]:.0f} KB", ha="center", va="bottom", fontsize=8, fontweight="bold")
    ax2.text(1, c_lat[1] * 1.25, f"{c_lat[1]:.0f} us ({c_lat[0]/c_lat[1]:.1f}x)\n{c_kb[1]:.0f} KB ({c_kb[0]/c_kb[1]:.1f}x省)",
             ha="center", va="bottom", fontsize=7.8, fontweight="bold", color=PALETTE["navy"])

    # (c) BIP-152 Compact Block broadcast size
    cmp = hw["compact_block_500tx"]
    b_labels = ["完整二进制块\n(501 x 168B)", "Compact Block\n(6B 短 TxID)"]
    b_vals = [cmp["full_block_bytes"], cmp["compact_bytes"]]
    ax3.bar([0, 1], b_vals, width=0.45, color=[PALETTE["slate"], PALETTE["blue"]])
    ax3.set_yscale("log")
    ax3.set_xticks([0, 1])
    ax3.set_xticklabels(b_labels, fontsize=8.5)
    ax3.set_ylabel("广播流量 (Bytes, 对数)")
    ax3.set_title("(c) BIP-152 紧致块广播带宽")
    ax3.set_ylim(500, max(b_vals) * 5.5)
    ax3.text(0, b_vals[0] * 1.25, f"{b_vals[0]:,} B\n(1.0x)", ha="center", va="bottom", fontsize=8, fontweight="bold")
    ax3.text(1, b_vals[1] * 1.25, f"{b_vals[1]:,} B\n({b_vals[0]/b_vals[1]:.1f}x, 省{cmp['saved_pct']:.1f}%)",
             ha="center", va="bottom", fontsize=7.8, fontweight="bold", color=PALETTE["blue"])

    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, "fig5_hardware_friendly.svg"), format="svg", bbox_inches="tight")
    if png_dir:
        fig.savefig(os.path.join(png_dir, "fig5_hardware_friendly.png"), format="png", dpi=200, bbox_inches="tight")
    plt.close(fig)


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
    print(f"Generated 5 vector SVG charts in {out_dir}")


if __name__ == "__main__":
    main()
