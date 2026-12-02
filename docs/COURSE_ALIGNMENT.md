# 课程要求与纯 Go 实现对照

依据课程目录 `build blockchain.pptx` 第 41、42 页和 `评分表.xlsx` 的 Sheet1。本仓库已重建为纯 Go 项目，旧版本只保留在 Git 历史中，旧账本与钱包不作为新协议输入。

来源路径从仓库根目录解析为 `../课件/课程项目/`。课件明确允许 HTTP 多端口模拟三个节点、任选数据库或文件格式、指令触发 PoW，并且无需界面。

| 课程要求 | 实现位置 | 验证证据 |
|---|---|---|
| 链式结构、区块头 | `block.go` 的 BlockHeader、Block、NewGenesisBlock、validateNext | 区块链接、版本和篡改拒绝测试 |
| 交易列表及 coinbase | `transaction.go` 的 Transaction、coinbase；`block.go` 的 validateNext | 奖励、重复及超额 coinbase、普通交易列表测试 |
| 交易池 | `chain.go` 的 Submit、MergePool、validPool | 重放、透支、依赖合并、重启恢复测试 |
| HASH、Merkle 根 | `encoding.go`、`block.go` | 空树、单叶、奇数叶、顺序与错误根测试 |
| 公私钥 | `wallet.go` 的 ECDSA P-256；`transaction.go` 签名验证 | 伪造签名、钱包与签名转账测试 |
| 文件存储，节点隔离 | `storage.go`、`journal.go`、`compaction.go`、`state_lock*.go`、node 的 `--data` | 增量日志、自动快照、中断恢复、进程独占、终止后解锁、失败不改缓存 |
| PoW，可用指令触发 | `block.go` 的 mineBlockContext、`mining.go`；CLI mine 与任务命令 | PoW 校验、取消、任务状态及活动挖矿期间查询测试 |
| 启动 flag、挖矿、交易指令 | `main.go` | node、wallet、send、mine、balance 等 CLI |
| 区块同步 | `node.go` 的 Synchronize、fetchExtension、fetchChain、/receive-block | 单块广播、共同锚点后缀追赶、跨页分叉、离线和模拟分区恢复 |
| 交易同步 | `node.go` 的 /transactions、/receive-transaction、Synchronize | 广播后才启动第三节点，验证其获得未确认交易 |
| 多端口三节点或 P2P | `node.go`、`demo.go`、`start-nodes.ps1` | 三个独立进程、握手交换邻居、链头一致 |
| 无需界面 | CLI 与 JSON API | 当前无前端依赖 |

## 评分口径

组件 40%、数据存储 15%、多节点 15%、独特设计 20%、清晰度 10%。课件把六个组件列为链式结构、区块、交易、PoW、P2P、CLI，每个 8% 但总额封顶 40%；不能直接算成 48%。评分表最后一项是文档清晰，课件最后一项是代码清晰可读，交付同时覆盖两者。

可作为独特设计证据的部分是链与交易池统一的校验日志、状态与查询索引、晚加入交易同步、分页期间链头一致性检查、依赖交易重试、故障回滚，以及节点健康和失败退避。分数由教师依据实际提交与演示决定，本表不预估得分。

进一步维护能力包括自动快照整理、持久化邻居和移除标记、历史健康信息恢复，以及可查询、可取消的异步挖矿任务。它们对应明确的测试与 CLI，不把额外能力自动换算成得分。

## 教学示例与实现选择

保留账户余额和 nonce 模型；课件先介绍 From/To/Value，再介绍 UTXO，最低要求未强制 UTXO。选择 Go 标准库 ECDSA P-256，对应课件的 elliptic/ecdsa 组件；没有复刻示例中的 Bitcoin Base58 地址。网络使用 HTTP 对等请求，配合节点交换与握手，不依赖 libp2p。

## 验收与仍需完成的交付

运行 `go test -v ./...`、`go vet ./...`、构建后 `course-chain.exe demo`。当前测试覆盖本机多进程，不将其描述为跨机器部署或生产安全验证。最终仍需补充个人及团队信息，按照老师要求整理提交格式，并在答辩电脑验收。

`verify.ps1 -Benchmarks -SoakSeconds 30` 可统一运行本机检查、查询基准和限时持续测试。`verify-network.ps1` 已在本机三节点验证脚本流程，真实主机部署按用户安排暂缓，不能把这一脚本测试视为真实跨机器结果。详见 `NETWORK_TEST.md`。
