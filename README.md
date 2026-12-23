# Campus-Chain v3：面向硬件友好与体系结构并行的纯 Go 教学区块链

面向区块链课程项目（“来一条自己的链”）的纯 Go 标准库实现（Go 1.22+，**零第三方依赖**）。

本项目从**数字 IC 设计与计算机体系结构**视角出发，摒弃教学链常见的 JSON 哈希、固定难度与 HTTP 轮询，在极简、清晰的分层架构内实现：

1. **116 字节定长规范二进制区块头 + SHA-256 Midstate + 多核 SPMD 无锁 PoW**：严格压入 $\le 119\text{ B}$ 的双 SHA-256 分组边界，复用 Chunk 0 Midstate 并以 64B Cache-Line 填充消除伪共享，相对 JSON 基线取得 **34.94×** 吞吐加速；配合 256-bit `nBits`、**LWMA 动态难度**与**累计工作量（Cumulative Chainwork）最重链规则**。
2. **四级并行区块验证流水线 + 三方执行引擎对照（Sequential / Static DAG / Dynamic Block-STM）+ 8 路并行 SMT**：通过并行 ECDSA 验签、静态依赖图拓扑波次调度（Sealevel 范式）、动态 MVCC+RAW 冒险投机执行（Block-STM 范式）及 8 路前缀分片无锁 SMT 提交，在 500 笔交易大块上实现 **3.74×–3.86×** 端到端加速，并通过精确按序提交语义与对抗性测试证明完全杜绝乱序双花。
3. **可验证世界状态（256 层 SMT `StateRoot`）+ 域分离 Merkle 树 + 真·SPV 轻节点**：仅同步 116B 区块头节省 **98.72%** 带宽，通过 ~300 B 位图压缩证明同时支持存在性与不存在性核验，并可当场拆穿恶意全节点篡改余额。
4. **原生 TCP 长度前缀二进制 P2P 协议 + 节点隔离 CRC32 WAL 存储**：实现 `Version/VerAck` 握手自动组网、`Inv/GetData` 去重泛洪、`Headers-First` + 指数步长 `BlockLocator`（$O(\log N)$ 分叉定位）、晚加入节点补拉交易池、费率优先与 **RBF** 内存池。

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
pwsh -ExecutionPolicy Bypass -File scripts/run-3nodes.ps1

# 5. 一键复现微体系结构消融实验并重新生成 4 张高清科研图表
./data/bin/campus-chain.exe bench --json data/bench_results.json
python scripts/plot_charts.py data/bench_results.json docs/figures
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
│   ├── run-3nodes.ps1   # 真实 3 独立进程 TCP 组网、加密钱包、RBF 与 SPV 验收脚本
│   ├── plot_charts.py   # 矢量科研图表自动绘制脚本（无损 SVG）
│   └── export_report.py # 一键导出内嵌矢量 SVG 的 PDF 与 Word (.docx) 书面报告
├── docs/
│   ├── REPORT.md        # 书面课程项目实验报告（含矢量图表、安全证明与三进程实录）
│   ├── REPORT.pdf       # 排版精致的可直接提交 PDF 版本（全矢量图表）
│   ├── REPORT.docx      # 可二次编辑的 Word 版本（OOXML 矢量 SVG 内嵌）
│   ├── COURSE_ALIGNMENT.md # 课程要求与评分表逐项对照
│   └── figures/         # 5 张无损矢量 SVG 图表
└── go.mod               # 纯 Go 标准库，零外部依赖
```

---

## 交付文档导航

- 书面实验报告：[docs/REPORT.md](docs/REPORT.md)（另已导出 [docs/REPORT.pdf](docs/REPORT.pdf) 与 [docs/REPORT.docx](docs/REPORT.docx)）
- 课程要求与评分表对照：[docs/COURSE_ALIGNMENT.md](docs/COURSE_ALIGNMENT.md)
- 历史版本归档：原 v2 版本保留在 Git 分支 `archive/v2`。
