# 来一条自己的链

面向复旦区块链课程项目的纯 Go 教学实现。按课程要求实现独立区块头、交易列表及 coinbase、Merkle 根、公私钥与签名、PoW、交易池、分节点文件存储、三节点 HTTP 通信和 CLI。只依赖 Go 标准库，需要 Go 1.22 或更新版本。

旧实现已退出当前源码；历史提交可在 Git 中查看。本项目使用新网络 `fdu-course-chain-v2`，旧账本、钱包和协议不兼容，不提供自动改写历史的迁移。

## 快速验证

在仓库根目录的 PowerShell 中执行：

```powershell
go test -v ./...
go vet ./...
go build -o data/bin/course-chain.exe .
./data/bin/course-chain.exe demo
```

`demo` 自动启动三个独立进程，演示显式 coinbase 与 Merkle 根、签名转账、晚加入节点接收未确认交易、交易池重启恢复、错误交易和区块拒绝、离线追赶。结果与每个节点的独立状态文件和日志保存在 `data/course-v2/demos/` 的新目录，结束时关闭所有演示进程。

演示验证 Alice 最终余额 138、Bob 余额 12，三个节点高度均为 3、链头相同。程序逐项验证实际状态后才输出 PASS；异常时返回非零退出码。`demo --output 新目录` 可指定一个尚不存在的目录，已有目录不会被覆盖。

## 启动常驻实验网络

```powershell
./start-nodes.ps1
```

脚本构建 Go 程序，检查端口，启动 9001 至 9003 三个后台节点；按 Enter 停止。节点数据和日志位于 `data/course-v2/`。项目不需要界面，浏览节点根地址会显示 JSON 状态。

单独启动：

```powershell
./data/bin/course-chain.exe node --port 9001 --data data/course-v2/node-9001.json --peer http://127.0.0.1:9002 --sync-interval 3s
```

`--peer` 可重复；`--sync-interval 0` 关闭周期同步。默认只监听本机。跨机器实验可指定 `--host` 和可达的 `--advertise http://地址:端口`，当前验收使用同机三进程，未声称完成跨机器测试。

## 钱包与转账

在另一个终端执行：

```powershell
$chain = './data/bin/course-chain.exe'
& $chain wallet --file wallets/alice-v2.json
& $chain wallet --file wallets/bob-v2.json
$alice = (Get-Content wallets/alice-v2.json -Raw | ConvertFrom-Json).address
$bob = (Get-Content wallets/bob-v2.json -Raw | ConvertFrom-Json).address
& $chain mine --address $alice
& $chain send --file wallets/alice-v2.json --to $bob --amount 12
& $chain mine --address $alice
& $chain balance --node http://127.0.0.1:9002 --address $bob
& $chain blocks --from 0
& $chain pending
& $chain peers
& $chain sync
& $chain add-peer --peer http://127.0.0.1:9003
```

命令默认连接 9001，可通过 `--node` 更换。新钱包拒绝覆盖已有文件。公钥采用小写压缩 P-256 编码，私钥为本地明文 32 字节标量，仅用于教学。节点接收已签名交易，不接收私钥。命令行会在签名前规范收款地址；网络上的签名交易要求地址使用规范小写。

## 源码结构

| 文件 | 职责 |
|---|---|
| `block.go` | BlockHeader、Block、创世块、Merkle 树、PoW、coinbase 与区块校验 |
| `transaction.go` | 普通交易、显式 coinbase、交易哈希与世界状态转换 |
| `wallet.go` | ECDSA P-256 密钥及压缩公钥地址 |
| `chain.go` | 区块链、交易池、分叉选择、依赖合并、挖矿与账户查询 |
| `storage.go` | 版本化链及交易池文件、重启验证、临时文件替换 |
| `state_lock*.go` | 节点进程独占账本，进程退出或被终止时由操作系统释放 |
| `timestamp.go` | 两分钟未来时间容差及入池、区块接收、重启时的时间检查 |
| `node.go` | HTTP 消息、握手、节点交换、单块广播、分页链同步和交易池同步 |
| `main.go` | CLI、节点参数、服务生命周期 |
| `demo.go` | 隔离数据与端口的三进程验收演示 |
| `blockchain_test.go`、`node_test.go` | 协议、存储、并发及通信回归测试 |

课程要求与测试的对应见 [验收对照](docs/COURSE_ALIGNMENT.md)，协议细节见 [实验报告](docs/REPORT.md)，现场讲解见 [答辩说明](docs/DEFENSE.md)。

## 边界

这是课程实验链：难度固定为三个十六进制零，每块奖励 50；每块最多 100 笔普通交易，额外包含一笔 coinbase。账户模型与 nonce 防止透支和重放。没有自动竞争挖矿、难度调整、手续费或智能合约；课程允许命令触发出块。

交易池和账本一起持久化。节点启动前规范化路径并独占 `<状态文件>.lock`，第二个使用同一状态路径的节点会报错退出；锁由操作系统持有，进程被终止后自动释放。锁文件保留不代表仍被占用，不应手动删除活跃锁文件。Windows 使用不共享文件句柄，Linux/macOS 使用非阻塞 flock；目前运行验收在 Windows 完成。正常退出时等待 HTTP 处理器与后台同步结束后才释放锁。

区块、入池交易和启动读取的状态不允许超过本机时钟两分钟；负时间也会被拒绝。交易池拉取会过滤过远的未来交易，避免它抬高挖矿时间。历史结构和签名重放不读取墙钟，但接收候选链前检查其最新时间。节点时钟需保持合理同步；未来数据在时钟追上后可重新提交。

采用临时文件、文件同步及重命名替换；写入失败不切换内存状态，但重命名的掉电保证依赖操作系统，未等同于事务数据库。每次保存整个状态，适合小规模教学。

节点最多保留 64 个邻居、4096 笔待确认交易，分页追赶最多 100000 个区块。未认证 HTTP、明文钱包及低难度 PoW 不构成生产安全方案。尚无性能基准或跨机器验收。
