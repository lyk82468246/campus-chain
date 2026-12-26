# Campus-Chain v3：面向多核并行验证的硬件友好型纯 Go 教学区块链

面向区块链课程项目（“来一条自己的链”）的纯 Go 标准库实现（Go 1.22+，**零第三方依赖**）。

本项目从**数字 IC 设计与计算机体系结构**视角出发，摒弃教学链常见的 JSON 哈希、固定难度与 HTTP 轮询，在极简、清晰的分层架构内实现：

1. **全定长硬件友好二进制报文格式（116B 区块头 + 168B 定长交易）+ SHA-256 Midstate + 多核 SPMD PoW**：区块头严格压入 $\le 119\text{ B}$ 的双 SHA-256 分组边界，复用 Midstate 与 64B Cache-Line 对齐获得 **58.25×** 吞吐加速；交易定长 168B（内存不含指针）并强制 **规范低-S `[64]byte` 签名**（参考 BIP-62 与以太坊 EIP-2，协议层根治签名延展性），501 笔交易大块解码仅需 **1 次堆分配（118.6× vs JSON，48.6× vs Go Gob）**；配合 256-bit `nBits`、**LWMA 动态难度**与**累计工作量最重链规则**。
2. **四级并行区块验证流水线 + 三方执行引擎对照 + 不可变 CoW 路径复制 SMT**：实现顺序基线、静态 DAG（编译器静态调度 / Sealevel 范式）与动态 Block-STM（Tomasulo / MVCC 范式）三方对照；状态树采用不可变 CoW 路径复制（10,000 账户单块堆内存分配降至原来的 **1/153.8**，提速 **7.8×**）叠加 8 路前缀并行提交（最高 **4.21×** 端到端加速），并通过对抗性测试验证完全杜绝乱序双花。
3. **BIP-152 致密区块 + 位图压缩 SMT + 独立 SPV 轻节点**：大块广播使用 6B 短 TxID 节省 **96.10%** 带宽；SPV 轻节点仅同步 116B 区块头节省 **98.66%** 带宽，通过 322–354B 位图压缩证明识别并拒绝恶意全节点伪造余额。
4. **原生 TCP 长度前缀二进制 P2P 协议 + 节点隔离 CRC32 WAL 存储**：实现对称 `Version/VerAck` 握手自动组网与双向建连去重、`Inv/GetData` 去重泛洪、`Headers-First` + 指数步长 `BlockLocator`（$O(\log H)$ 共同祖先定位与跨批次续拉）、晚加入节点补拉交易池、费率优先与 **RBF** 内存池。

---

## 快速验证（一键复现）

```powershell
# 1. 静态检查与全套单元测试（含 3 引擎等价性 Fuzz、防双花对抗测试、LWMA 最重链与 SPV 测试）
go vet ./...
go test -count=1 -v ./...

# 2. 构建 CLI
go build -o data/bin/campus-chain.exe ./cmd/chain

# 3. 一键 6 阶段端到端验证（含 SPV 拆穿恶意全节点）
./data/bin/campus-chain.exe demo

# 4. 真实 3 个独立操作系统进程 TCP 组网 + RBF + SPV 轻节点验证
#    Windows (PowerShell):
pwsh -ExecutionPolicy Bypass -File scripts/run-3nodes.ps1
#    Linux / macOS (Bash):
bash scripts/run-3nodes.sh

# 5. 一键复现微体系结构消融实验并重新生成全部 6 张无损矢量图表与书面报告
./data/bin/campus-chain.exe bench --json data/bench_results.json
python scripts/export_report.py
```

---

## 目录结构

```text
campus-chain/
├── cmd/chain/           # CLI 入口（node / wallet / send / mine / light / demo / bench 等）
├── internal/
│   ├── crypto/          # ECDSA P-256、Base58Check 校验地址、AES-GCM 加密钱包、域分离哈希、SHA-256 Midstate
│   ├── core/            # 116B 规范二进制 BlockHeader、Transaction、抗尾复制篡改域分离 Merkle 树与 Proof
│   ├── state/           # 256 层 Sparse Merkle Tree (SMT)、8 路前缀分片并行提交、位图压缩 StateProof
│   ├── exec/            # 四级验证流水线：并行验签 + Sequential / Static DAG / Dynamic Block-STM 三引擎
│   ├── consensus/       # 256-bit nBits Target、LWMA 动态难度、Cumulative Chainwork、Cache-Line 对齐 SPMD PoW
│   ├── storage/         # 节点隔离 CRC32 二进制区块 WAL（支持崩溃截断尾部恢复）与原子交易池快照
│   ├── chain/           # 区块 DAG、最重链分叉重组（Reorg）、指数步长 BlockLocator、费率优先与 RBF 交易池
│   ├── p2p/             # 原生 TCP 帧协议节点、轻量本地 HTTP CLI 控制口、独立 SPV 轻节点 LightClient
│   └── demo/            # 端到端演示与微体系结构消融实验套件
├── scripts/
│   ├── run-3nodes.ps1   # 真实 3 独立进程 TCP 组网、加密钱包、RBF 与 SPV 验收脚本（Windows）
│   ├── run-3nodes.sh    # 真实 3 独立进程 TCP 组网、加密钱包、RBF 与 SPV 验收脚本（Linux / macOS）
│   ├── plot_charts.py   # 矢量科研图表自动绘制脚本（无损 SVG + PDF）
│   └── export_report.py # 一键编译 LaTeX 矢量 PDF 与 OOXML SVG Word (.docx) 书面报告
├── docs/
│   ├── REPORT.tex       # 原生 LaTeX 课程论文源文件（ctexart + booktabs + 矢量 PDF 插图）
│   ├── REPORT.pdf       # xelatex 编译生成的学术论文级矢量 PDF（10 页）
│   ├── REPORT.md        # Markdown 同步版实验报告
│   ├── REPORT.docx      # Word 学术三线表 + OOXML 矢量 SVG 版本
│   ├── COURSE_ALIGNMENT.md # 课程要求与评分表逐项对照
│   └── figures/         # 6 张学术风格无损矢量图（.svg + .pdf）
└── go.mod               # 纯 Go 标准库，零外部依赖
```

---

## 交付文档导航

- 书面实验报告：[docs/REPORT.md](docs/REPORT.md)（另已导出 [docs/REPORT.pdf](docs/REPORT.pdf) 与 [docs/REPORT.docx](docs/REPORT.docx)）
- 课程要求与评分表对照：[docs/COURSE_ALIGNMENT.md](docs/COURSE_ALIGNMENT.md)
- 历史版本归档：原 v2 版本保留在 Git 分支 `archive/v2`。
