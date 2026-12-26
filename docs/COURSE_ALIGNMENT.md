# 课程项目要求与评分表对照

依据课程目录 `../课件/课程项目/build blockchain.pptx`（第 41–42 页）与 `../课件/课程项目/评分表.xlsx`。

## 一、功能要求逐项对照

| 课程要求 | 实现位置 | 验证证据 |
|---|---|---|
| 链式结构、区块头 | `internal/core/header.go`（116B 定长二进制 `BlockHeader`）、`internal/chain/blockchain.go` | `TestHeaderExact116BytesAndMidstate`、`TestHeaviestChainReorgAndOrphanRecovery` |
| 交易列表及 coinbase | `internal/core/transaction.go`、`internal/exec/pipeline.go` | `TestTransactionAndBlockBinaryCodec`、`TestMempoolRBFAndFeePriorityAndPersistence` |
| 交易池 | `internal/chain/mempool.go`（费率优先 + RBF + 防重放/透支） | `TestMempoolRBFAndFeePriorityAndPersistence`、`demo` & `scripts/run-3nodes.ps1` |
| HASH、Merkle 根 | `internal/crypto/hash.go`、`internal/core/merkle.go`（域分离 + 抗 CVE-2012-2459） | `TestMerkleProofAllSizesAndAntiMalleability` |
| 公私钥 | `internal/crypto/keys.go`（ECDSA P-256 + Base58Check + AES-256-GCM 加密钱包） | `TestBase58CheckAndKeys`、`TestWalletEncryptedRoundTrip` |
| 文件存储，多节点隔离 | `internal/storage/store.go`（节点独立目录、CRC32 WAL + 原子 mempool 快照） | `TestStoreBlockLogCrashTailRecoveryAndMempool`、`demo` 阶段 4 |
| PoW（指令触发、不阻塞主进程） | `internal/consensus/pow.go`（Midstate + 64B 对齐多核 SPMD，挖矿不持链锁） | `TestMineMidstateSPMDProducesValidPoW`、CLI `mine` |
| 启动 flag、模拟挖矿、模拟交易 | `cmd/chain/main.go`（`node`/`wallet`/`send`/`mine`/`light`/`demo`/`bench`） | `scripts/run-3nodes.ps1` 真实三进程 CLI 实录 |
| 区块同步与交易同步 | `internal/p2p/node.go`（原生 TCP：`Version`/`Inv`/`GetData`/`Headers-First`/`BlockLocator`/`GetMempool`） | `TestThreeNodeTCPSyncAndLightClientCatchesMaliciousNode`、`demo` 阶段 3、5 |
| 多端口三节点 / P2P 通信 | `internal/p2p/` + `scripts/run-3nodes.ps1`（3 个独立操作系统进程与隔离数据目录） | 真实 3 进程全互联收敛实录与自动化测试 |
| 无需界面 | 纯 CLI + JSON 输出 | 零前端依赖，纯 Go 标准库 |

## 二、评分表权重对照

| 评分项 | 权重 | 对应交付物与证据 |
|---|---:|---|
| **组件完备**（链式结构、区块、交易、共识、P2P、CLI） | 40% | 六大组件全部在独立子包完整实现并通过 `go test -count=1 -v ./...` |
| **数据存储完整有效** | 15% | 节点隔离二进制 `blocks.bin`（CRC32 校验 + 崩溃尾截断恢复）与原子 `mempool.bin` |
| **可多节点运行并通信** | 15% | 原生 TCP 三独立进程握手全互联、邻居发现、区块/交易同步、晚加入追赶与离线重连收敛 |
| **独特设计** | 20% | ① 全定长硬件友好二进制报文格式（116B 双分组头 + 168B 内存无指针交易 + 规范低-S 抗延展签名，501 笔交易块解码仅 1 次分配、118.6× vs JSON）+ Midstate/SPMD PoW（58.25× vs JSON）+ LWMA/Chainwork；② 四级验证流水线 + Sequential / Static DAG / Block-STM 三引擎对照 + 不可变 CoW 路径复制 8 路并行 SMT（10,000 账户单块堆内存分配降至原来的 1/153.8，最高 4.21× 端到端加速）+ 按序提交防双花验证；③ BIP-152 致密区块（省 96.1% 广播带宽）+ 256 层位图压缩 SMT 与独立 SPV 轻节点防伪造核验 |
| **文档清晰 / 代码清晰可读** | 10% | 8 个高内聚子包（零外部依赖）、`README.md`、含 6 张无损矢量 SVG 图表与横向架构对照的 `docs/REPORT.md` 及矢量 PDF / OOXML SVG Word 交付版 |
