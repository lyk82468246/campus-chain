# 课程项目实验报告：从体系结构与硬件友好视角设计的极简区块链（Campus-Chain v3）

> **姓名**：（请填写）　｜　**学号**：（请填写）　｜　**项目类型**：单人独立完成　｜　**技术栈**：Go 1.22+（纯标准库，零第三方依赖）

---

## 1. 设计动机与系统总览

传统教学区块链普遍采用“JSON/Gob 变长序列化 + 固定前导零 PoW + 单线程顺序执行 + 全量状态拷贝 + HTTP 轮询”的最小模型。这种实现虽能演示基本概念，却回避了现代区块链系统的核心工程矛盾：**如何在保证密码学去信任安全的前提下，从线协议、计算、内存层级到网络 I/O 实现全链路硬件友好与多核并行扩展**。

结合数字 IC 设计与计算机体系结构的方法论，本项目在严格满足区块链课程项目全部基础要求的前提下，围绕**“全定长硬件友好线协议 → 多核并行验证流水线与精确提交安全 → 不可变 CoW 稀疏状态树 → 密码学自证轻节点 → 原生二进制 P2P 与紧致块广播”**构建了高度克制、零冗余的纯 Go 区块链系统：

```mermaid
flowchart LR
    subgraph Node["全节点 (Full Node)"]
        direction TB
        TCP["原生 TCP 二进制 P2P\n(Headers-First / BlockLocator / BIP-152 Compact Block / Proof)"]
        MEM["费率优先 + RBF 交易池"]
        PIPE["四级并行验证流水线\n1. 多核低-S ECDSA 验签\n2. Static DAG / Block-STM 并行执行\n3. 8路并行不可变 CoW SMT 提交\n4. CRC32 WAL 原子落盘"]
        POW["硬件友好 PoW 引擎\n116B 定长头 + SHA-256 Midstate\n+ 64B 对齐多核 SPMD + LWMA"]
        DAG["区块 DAG & 最重链选择\n(Cumulative Chainwork)"]
        TCP <--> MEM
        TCP <--> DAG
        MEM --> POW
        POW --> PIPE
        DAG --> PIPE
    end
    CLI["CLI 客户端\n(wallet / send / mine)"] -->|本地 HTTP RPC| Node
    SPV["独立 SPV 轻节点\n(仅同步 116B 区块头)"] <-->|TCP GetHeaders / GetTxProof / GetStateProof| TCP
```

### 模块分层与代码结构

全部核心逻辑拆分为 8 个高内聚 `internal/` 子包与 1 个 CLI 入口，零第三方依赖：

| 包路径 | 核心职责 |
|---|---|
| `internal/crypto` | ECDSA P-256、定长 64B 规范低-S 签名（抗延展性）、Base58Check 校验地址、AES-256-GCM 加密钱包、域分离哈希、SHA-256 Midstate |
| `internal/core` | 116B 定长 `BlockHeader`、168B 零堆指针定长 `Transaction`、抗尾复制篡改域分离 Merkle 树与包含证明 |
| `internal/state` | 256 层不可变路径复制（CoW）SMT 世界状态、8 路前缀分片并行提交、位图压缩存在/不存在性 `StateProof` |
| `internal/exec` | 四级区块验证流水线：多核验签 + **顺序基线 / 静态 DAG 调度 / 动态 Block-STM 投机执行**三引擎 |
| `internal/consensus` | Bitcoin 风格 256-bit `nBits` 紧致目标、LWMA-1 动态难度调整、累计工作量 `Chainwork`、SPMD 多核 PoW |
| `internal/storage` | 节点隔离的 CRC32 二进制区块追加日志（支持崩溃尾部截断恢复）与原子交易池快照 |
| `internal/chain` | 区块 DAG 管理、最重链分叉重组（Reorg）与孤块回池、指数步长 `BlockLocator`、费率优先与 RBF 交易池 |
| `internal/p2p` | 原生 TCP 帧协议节点、邻居发现、`Headers-First`、**BIP-152 Compact Block**、独立 SPV 轻节点 |
| `cmd/chain` & `internal/demo` | CLI 命令行工具、一键三节点+轻节点反作恶演示、可复现全链路消融实验套件 |

---

## 2. 核心架构创新（对应评分表“独特设计 20%”）

### 2.1 数字 IC / ASIC 视角：全定长零状态机线协议（116B 区块头 + 168B 交易）与 SHA-256 Midstate

在硬件解析与密码学加速器设计中，**变长编码（JSON / RLP / ASN.1 DER TLV）** 需要串行状态机逐字节拆包并触发频繁堆分配；而 SHA-256 以 **64 字节（512 bit）** 为基本分组且末尾填充至少占 **9 字节**，因此只要区块头 $\le 119\text{ B}$ 即可严格压入 **2 个 SHA-256 分组**（避免多耗整整一轮第 3 分组压缩）。

1. **116 字节定长小端序 `BlockHeader`**（`internal/core/header.go`），同时承诺 `PrevHash`、`MerkleRoot` 与 `StateRoot`：

| 字节偏移 | 长度 | 字段 | 类型 | SHA-256 分组归属 |
|---:|---:|---|---|---|
| `0..1` | 2 B | `Version` | `uint16` | **Chunk 0（Bytes 0..63，挖矿全程静态不变）** |
| `2..3` | 2 B | `Network` | `uint16` (`0xFD03`) | Chunk 0 |
| `4..7` | 4 B | `Height` | `uint32` | Chunk 0 |
| `8..39` | 32 B | `PrevHash` | `[32]byte` | Chunk 0 |
| `40..63` | 24 B | `MerkleRoot[0:24]` | `[24]byte` | Chunk 0（恰好对齐 64B 边界） |
| `64..71` | 8 B | `MerkleRoot[24:32]` | `[8]byte` | **Chunk 1（52B 数据 + 12B 填充 = 64B）** |
| `72..103` | 32 B | `StateRoot` | `[32]byte` | Chunk 1 |
| `104..107` | 4 B | `Timestamp` | `uint32` | Chunk 1 |
| `108..111` | 4 B | `Bits` | `uint32` | Chunk 1 |
| `112..115` | 4 B | `Nonce` | `uint32` | Chunk 1（紧邻尾部，迭代不污染 Chunk 0） |

2. **168 字节定长零堆指针 `Transaction` + 规范低-S `[64]byte` 签名**（`internal/core/transaction.go`, `internal/crypto/keys.go`）：
   - 摒弃变长 ASN.1 DER 签名（70–72B TLV），改为 8 字节对齐的定长 `[64]byte`（`r[32] || s[32]`），使整笔交易严格固定为 **168 字节**（`Type(1) + Network(2) + Nonce(8) + From(20) + To(20) + Value(8) + Fee(8) + Timestamp(4) + PubKey(33) + Signature(64)`）。
   - **双重收益**：硬件/解码器无需 TLV 状态机，可按固定步长 $\text{offset} = 120 + 168i$ 做 $O(1)$ 随机访问，500 笔交易大块反序列化仅需 **1 次连续切片分配**；同时强制 **BIP-62 / EIP-2 低-S 规范（$1 \le s \le N/2$）**，根治 ECDSA 签名延展性漏洞（单元测试验证翻转 $s \to N-s$ 被严格拒绝）。
3. **SHA-256 Midstate + Cache-Line 对齐多核 SPMD PoW + LWMA 最重链**：
   - 利用 Go `crypto/sha256` 原生状态序列化对 Chunk 0 仅压缩一次，内层循环复用 Midstate 将每 Nonce 压缩轮数从 **3 轮降至 2 轮**（0 B/op、0 allocs/op）；4 次 `uint64` 寄存器比较替代 `big.Int`；worker 计数结构体按 **64 字节 Cache Line 填充**消除多核伪共享；共识层采用 **LWMA-1 动态调难**与**累计工作量（$\text{Work} = \sum \lfloor 2^{256}/(\text{target}+1) \rfloor$）最重链规则**。

---

### 2.2 计算机体系结构视角：四级验证流水线、三方执行引擎与不可变 CoW SMT

1. **Sequential（单核顺序基线）**：经典 In-Order 执行，作为正确性黄金参考。
2. **Static DAG 静态依赖图调度（类 CPU 静态乱序 / Solana Sealevel，`internal/exec/dag.go`）**：
   - 利用转账交易读写集 `{From, To}` 先验可知的特点，在 $O(N)$ 内划分无冲突拓扑波次（Wave $0 \to D-1$）：
     $$\text{wave}[i] = 1 + \max(\text{lastWave}[\text{From}_i], \text{lastWave}[\text{To}_i])$$
   - 同波次交易访问严格互斥账户，**无锁并发、0 RAW 回滚、0 MVCC 锁开销**，理论并行度上限 $\text{ILP}_{\text{avg}} = N / D$。
3. **Dynamic Block-STM 乐观投机并行执行（类 Tomasulo 超标量乱序 CPU / Aptos Block-STM，`internal/exec/blockstm.go`）**：
   - 无需先验读写集（天然支持动态智能合约）；64 路分片 **MVCC 多版本内存 $\leftrightarrow$ 物理寄存器重命名**（彻底消除 WAR/WAW 假依赖）；乐观并发执行 + 按序 `ReadSet` 版本校验，命中 **RAW 真数据冒险**则清除脏写并重执行。
4. **不可变路径复制（CoW）SMT 与 8 路并行前缀提交（`internal/state/smt.go`）**：
   - 彻底消除传统实现中每次建块都要递归深拷贝整棵状态树与全量账户映射表的内存墙硬伤：每个 `smtNode` 构造后严格不可变，更新 $k$ 个账户仅沿路径分配 $O(k \log N)$ 个新节点，其余子树与历史区块**零拷贝共享**（在 10,000 账户世界状态下节省 **153.8× 内存分配**）；
   - 同时按 `SHA256(address)` 高 3 bit 将 256 层稀疏树拆为 8 棵互不相交子树无锁并行更新，一举打破低冲突负载下 Stage-3 串行 SMT 的 **Amdahl 瓶颈**。

---

### 2.3 密码学自证闭环与 BIP-152 紧致块广播

- **抗二原像与抗尾复制篡改 Merkle 树**（`internal/core/merkle.go`）：域分离前缀（叶子 `0x00`、内部节点 `0x01`）+ 奇数层孤立节点提升（RFC 6962），根治 CVE-2012-2459。
- **位图压缩 256 层 SMT `StateProof` 与独立 SPV 轻节点**（`internal/state/proof.go`, `internal/p2p/light.go`）：32B `Bitmask` 将 8,192B 朴素证明压至 **386B（21.2× 压缩）**；独立轻节点仅同步 116B 区块头即可节省 **98.66%** 带宽，并可当场数学证伪篡改余额的恶意全节点。
- **BIP-152 Compact Block 紧致块广播**（`internal/p2p/wire.go`, `node.go`）：出块后广播 `116B Header + 168B Coinbase + 6B 短 TxID 列表`，对端直接由本地 Mempool 重建完整区块、仅对缺失下标发送 `MsgGetBlockTxn` 精准补拉，500 笔交易大块广播带宽缩减 **25.6×（省 96.10%）**。

---

## 3. 乱序并行执行的安全性与防双花论证

一个关键安全问题是：**引入乱序执行与并发调度后，会不会因线程交错引发双花或状态分歧？**

答案是**严格不会**。其安全性由体系结构“精确异常提交语义”与共识层密码学承诺双重锁死：

1. **类比超标量 CPU 的“乱序执行、按序提交（Execute Out-of-Order, Commit In-Order）”**：
   - 区块交易列表 `[Tx0, Tx1, ..., TxN]` 由区块头 `MerkleRoot` 密码学固定为不可篡改的程序顺序。
   - **静态 DAG** 在执行前将涉及同一账户的读写边严格串行化到不同拓扑波次（同账户双花交易必满足 $\text{wave}[\text{Tx1}] > \text{wave}[\text{Tx0}]$），物理消除并发竞争窗口。
   - **动态 Block-STM** 允许线程先投机执行 `Tx1`，但顺序验证阶段必核对 `Tx1` 读过的账户版本：一旦前序 `Tx0` 扣减余额或递增 Nonce，验证必触发 **RAW 冒险中止**，清除 `Tx1` 脏写并强制重算；重算时 `Tx1` 看到真实状态必然报错，最终按序提交检查拒绝整个非法区块。
2. **协议与共识双保险**：
   - 严格校验 `tx.Nonce == account.Nonce`、`Balance >= Value + Fee` 及 BIP-62 低-S 签名唯一性；
   - 区块头中的 `StateRoot` 参与 PoW 哈希计算——任何实现偏差只要导致 1 bit 状态不同，就会被全网直接拒绝。
3. **自动化对抗测试**：
   - `TestOutOfOrderEnginesRejectAllDoubleSpends` 针对**同 Nonce 双花**、**连续 Nonce 透支双花**、**因果倒置（先花后收）**三类攻击验证 Sequential / Static DAG / Block-STM（1/4/8 线程）**100% 全部拦截**；
   - `TestParallelEnginesEquivalenceFuzz` 在 50 轮随机高争用区块 × 2/4/8 线程下验证三引擎 `StateRoot` **100% 逐字节等价**。

---

## 4. 定量消融实验与横向硬件友好度对比

测试环境：**Windows 11 (amd64)，Intel Core i5-1135G7（4 物理核 / 8 逻辑线程 @ 2.40 GHz），Go 1.27.3**。流水线采用 **1 次预热 + 5 次采样取中位数**；全部数据与 6 张无损矢量 SVG 图表均由 `campus-chain.exe bench --json data/bench_results.json` 与 `scripts/export_report.py` 一键复现。

### 4.1 实验一：区块头编码、Midstate 与多核 SPMD 消融

| 配置方案 | 吞吐率 (MH/s) | 单次延迟 (ns/hash) | 堆分配 | 相对 JSON 加速 | 相对单核 Midstate |
|---|---:|---:|---:|---:|---:|
| JSON Marshal + SHA-256d（1 核基线） | 0.531 | 1882.8 | 1184 B / 12 allocs | 1.00× | — |
| 116B 定长二进制，无 Midstate（1 核） | 4.359 | 229.4 | 0 B / 0 allocs | 8.21× | — |
| 116B 定长二进制 + Midstate（1 核） | 6.275 | 159.4 | 0 B / 0 allocs | 11.81× | 1.00× |
| 116B 二进制 + Midstate + SPMD（2 核） | 11.702 | 85.5 | 0 B / 0 allocs | 22.03× | 1.87× |
| 116B 二进制 + Midstate + SPMD（4 核） | 20.245 | 49.4 | 0 B / 0 allocs | 38.12× | 3.23× |
| 116B 二进制 + Midstate + SPMD（8 线程） | **31.715** | **31.5** | **0 B / 0 allocs** | **59.71×** | **5.05×** |

![PoW 编码、Midstate 与多核 SPMD 消融](figures/fig1_pow_ablation.svg)

### 4.2 实验二：Amdahl 瓶颈定位与三方执行引擎对比（500 笔签名交易/块）

#### (A) Stage-3 Amdahl 串行 SMT 瓶颈剖析（低冲突，1000 活跃账户）

| 流水线配置 | Workers | Stage 1 验签 (ms) | Stage 2 执行 (ms) | Stage 3 SMT (ms) | 总耗时 (ms) | 端到端加速 |
|---|---:|---:|---:|---:|---:|---:|
| 单核顺序基线（串行 SMT） | 1 | 43.95 | 1.27 | 36.49 | 81.72 | 1.00× |
| 并行验签 + Block-STM（串行 SMT） | 8 | 11.04 | 1.11 | **36.59** | 48.74 | 1.68× |
| 并行验签 + Block-STM + **8 路并行 CoW SMT** | 8 | 11.63 | 0.00 | **8.66** | **20.30** | **4.03×** |

![四级验证流水线 Amdahl 瓶颈定位与优化](figures/fig2_amdahl_pipeline.svg)

#### (B) 顺序 vs 静态 DAG vs 动态 Block-STM 三方对比（均启用 8 路并行 CoW SMT）

| 冲突负载 | 执行引擎 | Workers | 验签 (ms) | 执行 (ms) | SMT (ms) | 总耗时 (ms) | 加速比 | DAG 波次 (ILP) | RAW Aborts | StateRoot 一致 |
|---|---|---:|---:|---:|---:|---:|---:|---|---:|---|
| 低冲突 (0% 互斥) | Sequential | 1 | 44.02 | 0.00 | 38.13 | 82.15 | 1.00× | — | 0 | PASS |
| 低冲突 (0% 互斥) | Static DAG | 8 | 11.15 | 0.57 | 8.02 | 19.73 | **4.16×** | 1 (500.0×) | 0 | PASS |
| 低冲突 (0% 互斥) | Block-STM | 8 | 9.65 | 0.50 | 9.47 | **19.63** | **4.19×** | — | 0 | PASS |
| 中冲突 (40% 热点-8) | Sequential | 1 | 47.90 | 0.00 | 7.05 | 54.95 | 1.00× | — | 0 | PASS |
| 中冲突 (40% 热点-8) | Static DAG | 8 | 11.01 | 1.00 | 2.22 | 14.23 | 3.86× | 84 (6.0×) | 0 | PASS |
| 中冲突 (40% 热点-8) | Block-STM | 8 | 10.04 | 1.50 | 2.01 | **13.56** | **4.05×** | — | 466 | PASS |
| 高冲突 (90% 热点-4) | Sequential | 1 | 46.75 | 0.00 | 3.00 | 49.75 | 1.00× | — | 0 | PASS |
| 高冲突 (90% 热点-4) | Static DAG | 8 | 9.58 | 1.00 | 1.00 | **11.58** | **4.30×** | 334 (1.5×) | 0 | PASS |
| 高冲突 (90% 热点-4) | Block-STM | 8 | 12.04 | 1.51 | 1.00 | 14.55 | 3.42× | — | 839 | PASS |

![三方执行引擎端到端延迟与冲突代价对比](figures/fig3_three_way_exec.svg)

### 4.3 实验三：SPV 轻节点同步带宽与位图 SMT 证明体积

| 指标（20 块 × 50 笔交易，1000 活跃账户） | 体积 (Bytes) | 压缩 / 节省比例 |
|---|---:|---|
| 完整区块链体同步 | 173,760 B | 1.0×（全节点基线） |
| SPV 轻节点区块头同步（20 × 116 B） | **2,320 B** | **缩减 74.9×（节省 98.66% 带宽）** |
| 域分离 Merkle 交易包含证明（51 笔/块） | **210 B** | $O(\log_2 N)$ 兄弟路径 |
| 朴素未压缩 256 层 SMT 证明 | 8,192 B | $256 \times 32\text{ B}$ |
| 位图压缩 SMT 存在性 / 不存在性证明 | **386 B** | **21.2× 压缩** |

![SPV 带宽与密码学证明压缩效果](figures/fig4_spv_footprint.svg)

### 4.4 实验四：全链路硬件友好度横向消融（线解码、CoW 内存层级与紧致块 I/O）

为正面回答“硬件友好到底有多友好、相比常见实现优势何在”，我们在三个底层硬件敏感维度进行了量化实测：

| 实验维度 | 对比方案 | 延迟 / 体积 | 堆内存开销 | 堆分配次数 | 量化优势 |
|---|---|---:|---:|---:|---|
| **4A：500 交易块解码** | JSON（常见 Web 教学链） | 2899.8 µs / 219.9 KB | 450.6 KB | 6,029 | 1.0× 基线 |
| **4A：500 交易块解码** | Go Gob（典型 `Jeiwan` 教学链） | 1329.5 µs / 115.5 KB | 345.8 KB | 2,304 | 2.2× |
| **4A：500 交易块解码** | **Fixed-168B 定长二进制（本系统）** | **34.3 µs / 84.3 KB** | **88.0 KB** | **1** | **84.6× 提速，分配减少 6029×** |
| **4B：10,000 账户单块提交** | 全树深拷贝 Full-Clone SMT | 3014.9 µs | 3442.0 KB | 24,477 | 1.0× 基线 |
| **4B：10,000 账户单块提交** | **不可变 CoW 路径复制 SMT** | **397.2 µs** | **22.4 KB** | **160** | **7.6× 提速，内存分配省 153.8×** |
| **4C：500 交易块广播** | 完整二进制块广播 | 84,288 B | — | — | 1.0× 基线 |
| **4C：500 交易块广播** | **BIP-152 Compact Block** | **3,288 B** | — | — | **25.6× 缩减，省 96.10% 带宽** |

![全链路硬件友好度横向消融](figures/fig5_hardware_friendly.svg)

### 4.5 横向架构与硬件友好度综合对照

| 设计维度 | 典型 Go 教学链（JSON/Gob） | Bitcoin Core / btcd | Ethereum (Geth) | **Campus-Chain v3（本系统）** |
|---|---|---|---|---|
| 区块头编码与 SHA-256 分组 | 变长 JSON/Gob（3–5 组） | 80B 定长（2 组，Midstate） | 变长 RLP（~500B） | **116B 定长（含 StateRoot 仍严格 2 组 + Midstate）** |
| 交易编码与硬件解析复杂度 | 变长反射/状态机解析 | 变长 UTXO + Script + DER | 变长 RLP + 65B 签名 | **168B 严格定长零堆指针（0 状态机、1 alloc/块）** |
| ECDSA 签名抗延展性 | 通常未处理 | BIP-62/SegWit 修复 | EIP-2 低-S 规范 | **定长 64B + 强制低-S（$s \le N/2$）** |
| 区块验证并行化 | 单核串行 | 并行验签 + 串行 UTXO | 串行 EVM | **多核验签 + Static DAG / Block-STM 三引擎对照** |
| 状态树与历史共享 | 无状态根 / 全量重放 | 无 StateRoot（UTXO 集） | 16 叉 MPT（指针密集） | **256 层 CoW 不可变 SMT + 8 路并行提交 + 386B 证明** |
| 区块传播与轻节点 | 全量块推送 / 无 SPV | BIP-152 紧致块 + SPV | 区块体传播 + LES | **BIP-152 紧致块（省 96.1%）+ SPV 轻节点反作恶** |

---

## 5. 附录：真实三独立进程 TCP 组网与 SPV 核验实录

通过 `pwsh -File scripts/run-3nodes.ps1` 启动三个独立操作系统进程（`PID 29500 / 22912 / 5476`，独立端口 `:19101/:19102/:19103` 与独立存储目录），完整演示加密钱包创建、Midstate 挖矿、RBF 替换、握手自动发现全互联、紧致块广播同步、三节点收敛及独立 SPV 轻节点核验：

```text
=== Launching 3 Independent OS Processes (Native TCP P2P + Isolated WAL Directories) ===
PIDs: Node1=29500 (TCP :19101) | Node2=22912 (TCP :19102) | Node3=5476 (TCP :19103)

[Step 1] Create AES-256-GCM encrypted wallet (Alice) & plaintext wallet (Bob)
Alice (DPqnSWU2WWJ8r9a3Br53vXTpB9TaCU3oHN, encrypted=True)
Bob   (D7cShQDt9iMRQmCSQ5YiwkQ61drRtSyUJj, encrypted=False)

[Step 2] Mine Block #1 on Node 1 (Midstate SPMD PoW)
{"height":1,"hash":"000afcf23292...","mine_hashes":18757,"mine_ms":1.068,"mine_workers":8,"nonce":2598,"tx_count":1}

[Step 3] Submit transfer on Node 1 (fee=10), then replace via RBF (fee=50)
Initial Tx: {"hash":"d4c1ae3816f4...","rbf_replaced":false}
RBF Tx:     {"hash":"38b6c7b7e425...","rbf_replaced":true}

[Step 4] Mine Block #2 on Node 2 (confirming RBF tx synced from Node 1)
{"height":2,"hash":"000c210c76e2...","mine_hashes":2610,"mine_ms":0.531,"mine_workers":8,"nonce":4488,"tx_count":2}

[Step 5] Query independent Node 3 status & balances (3-node full mesh via handshake discovery)
Node 1 Tip: height=2 hash=000c210c76e2 peers=127.0.0.1:19102,127.0.0.1:19103
Node 2 Tip: height=2 hash=000c210c76e2 peers=127.0.0.1:19101,127.0.0.1:19103
Node 3 Tip: height=2 hash=000c210c76e2 peers=127.0.0.1:19101,127.0.0.1:19102
Alice on N3: {"address":"DPqnSWU2WWJ8r9a3Br53vXTpB9TaCU3oHN","balance":88000,"nonce":1}
Bob   on N3: {"address":"D7cShQDt9iMRQmCSQ5YiwkQ61drRtSyUJj","balance":12000,"nonce":0}

[Step 6] Standalone SPV Light Client verifies Bob's balance & tx inclusion against Node 3 (TCP :19103)
{
  "header_bytes": 232, "height": 2, "synced_headers": 2,
  "verified_account": {"address":"D7cShQDt9iMRQmCSQ5YiwkQ61drRtSyUJj","balance":12000,"nonce":0,"proof_bytes":66},
  "verified_tx":      {"block_height":2,"confirmations":1,"hash":"38b6c7b7e425...","proof_bytes":45}
}
[PASS] 3-Independent-Process TCP P2P + RBF + SPV Verification Complete.
```

---

## 6. 边界与展望

本项目定位于课程教学与微体系结构实验链：采用账户余额 + Nonce 模型，未实现图灵完备合约虚拟机、公网 NAT 穿透或 TLS 传输加密，网络验收均在本机多进程/多端口环境下完成。后续可在现有全定长协议与分层框架上自然扩展：面向 FPGA/Verilog 的 SHA-256 Midstate 与 168B 交易流式解析硬件卸载、以及支持 2-of-3 多签与 HTLC 跨链原子互换的定长栈式脚本引擎。
