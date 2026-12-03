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
./verify.ps1 -Benchmarks -SoakSeconds 30
```

`demo` 自动启动三个独立进程，演示显式 coinbase 与 Merkle 根、签名转账、晚加入节点接收未确认交易、交易池重启恢复、错误交易和区块拒绝、离线追赶。结果与每个节点的独立状态文件和日志保存在 `data/course-v2/demos/` 的新目录，结束时关闭所有演示进程。

演示验证 Alice 最终余额 138、Bob 余额 12，三个节点高度均为 3、链头相同。程序逐项验证实际状态后才输出 PASS；异常时返回非零退出码。`demo --output 新目录` 可指定一个尚不存在的目录，已有目录不会被覆盖。

`demo --soak 30s` 会在上述基础演示后继续运行三个进程：轮流出块，并用四个查询工作线程同时读取状态、余额、历史和交易。持续阶段会继续产生奖励，因此最终高度和 Alice 余额随实际出块数增加。`verify.ps1` 顺序完成静态检查、测试、构建和演示，可选基准与持续测试。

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
$submitted = & $chain send --file wallets/alice-v2.json --to $bob --amount 12 | ConvertFrom-Json
& $chain mine --address $alice
& $chain balance --node http://127.0.0.1:9002 --address $bob
& $chain blocks --from 0
& $chain pending
& $chain peers
& $chain sync
& $chain tx --hash $submitted.hash
& $chain history --address $alice --offset 0 --limit 20
& $chain peer-health
& $chain remove-peer --peer http://127.0.0.1:9003
& $chain add-peer --peer http://127.0.0.1:9003
```

命令默认连接 9001，可通过 `--node` 更换。新钱包拒绝覆盖已有文件。公钥采用小写压缩 P-256 编码，私钥为本地明文 32 字节标量，仅用于教学。节点接收已签名交易，不接收私钥。命令行会在签名前规范收款地址；网络上的签名交易要求地址使用规范小写。

`tx` 返回 pending/confirmed、所在区块及当前确认数；未知哈希返回 HTTP 404。`history` 分页列出账户的 coinbase、转出和转入，待确认交易在前，已确认记录按最新优先排序。分叉后查询和历史索引会重建，孤块普通交易可能重新显示为 pending。

`peer-health` 表示最近观测状态，包含失败次数、最近成功时间、下次自动重试时间和错误。自动同步对失败节点采用 1、2、4 秒递增、最多一分钟的退避，实际请求还受同步周期影响；手动 `sync` 跳过等待以便立即诊断。

邻居列表、移除标记和健康记录保存在 `<状态文件>.peers.json`。添加和移除立即原子保存，失败则不改变内存配置。重启时合并启动 seed，但已移除的 seed 仍保持移除，只有显式 `add-peer` 才重新启用。失败、恢复等健康状态变化立即保存；普通成功心跳最多每五秒刷新一次，正常退出补写最新记录，强制终止可能丢失最后几秒心跳。重启保留历史观测，但状态先标为 unknown，等待重新探测，避免把旧的 online 当成当前在线。损坏或网络不匹配的配置会报错，不静默重置。

新增 HTTP 查询包括 `GET /transactions/{hash}`、`GET /history/{address}?offset=0&limit=50`、`GET /peers/health`；运行时移除使用 `POST /peers/remove`，请求体为 `{"address":"http://host:port"}`。历史每页最多 100 条。验证失败返回 400，未知交易返回 404，本地存储失败返回 503。

## 日志维护与挖矿任务

默认累计 1024 个事件或 16 MiB 新增日志后，在下一次事件写入前自动将已提交的链与交易池整理成快照。阈值计算的是快照之后的事件，不包含快照本身；压缩保留全部有效区块历史，并不是删除旧块。可以用节点参数 `--compact-records`、`--compact-bytes` 调整，某项设为 0 即关闭该门槛，两项都为 0 关闭自动整理。

```powershell
& $chain compact
$job = & $chain mine-start --address $alice | ConvertFrom-Json
& $chain mine-status --job $job.id
& $chain mine-cancel --job $job.id
& $chain mining-jobs
& $chain mine --address $alice --timeout 30s
```

`compact` 在节点持有账本锁时执行，返回整理前后大小、移除的事件数量和当前高度。旧日志在新快照同步并替换成功前保持有效；失败不重置日志摘要。手动整理使用 `POST /compact`，请求体为 `{}`。

原 `mine` 是同步请求，支持 Ctrl+C、超时及请求断开取消；节点停止时也取消未完成计算。`mine-start` 创建异步任务并返回 ID，之后可查询和显式取消，对应 `POST /mining`、`GET /mining/{id}`、`POST /mining/{id}/cancel`。任务状态为 running、cancelling、cancelled、completed 或 failed。已经提交的区块不会被取消回滚，若取消与提交同时发生，最终状态可能仍为 completed，应查询任务结果确认。

节点最多并行四个异步任务，保留最近 128 个任务记录；任务历史不落盘，重启不自动恢复挖矿。课程默认难度低，任务可能在执行取消命令之前已经完成。

## 源码结构

| 文件 | 职责 |
|---|---|
| `block.go` | BlockHeader、Block、创世块、Merkle 树、PoW、coinbase 与区块校验 |
| `transaction.go` | 普通交易、显式 coinbase、交易哈希与世界状态转换 |
| `wallet.go` | ECDSA P-256 密钥及压缩公钥地址 |
| `chain.go` | 已确认与待确认状态缓存、增量区块验证、交易池及分叉选择 |
| `query.go` | 交易哈希索引、确认状态和账户历史分页 |
| `storage.go`、`journal.go` | 初始快照、追加式校验日志、重启重放及不完整尾部恢复 |
| `compaction.go` | 自动门槛及手动快照整理 |
| `state_lock*.go` | 节点进程独占账本，进程退出或被终止时由操作系统释放 |
| `timestamp.go` | 两分钟未来时间容差及入池、区块接收、重启时的时间检查 |
| `node.go` | HTTP 消息、握手、节点交换、单块广播、分页链同步和交易池同步 |
| `peers.go`、`peer_store.go` | 节点移除、健康记录、失败退避及配置持久化 |
| `mining.go` | 有限任务队列、挖矿状态、取消和退出清理 |
| `probe.go` | 多节点版本、创世块和链头的只读诊断 |
| `main.go` | CLI、节点参数、服务生命周期 |
| `demo.go` | 隔离数据与端口的三进程验收演示 |
| `soak.go` | 轮流出块与并发查询的限时持续测试 |
| `stability-test.ps1` | 最长七小时验证、每分钟资源采样与超时终止保护 |
| `*_test.go` | 协议、日志恢复、缓存一致性、并发、查询、通信和基准 |

课程要求与测试的对应见 [验收对照](docs/COURSE_ALIGNMENT.md)，协议细节见 [实验报告](docs/REPORT.md)，现场讲解见 [答辩说明](docs/DEFENSE.md)。

七小时长测曾在约 2 小时 41 分钟因存储 HTTP 503 提前退出，尚未通过；见 [长测失败排查](docs/STABILITY_INVESTIGATION.md)。`demo --soak 7h --soak-interval 1s` 支持出块间隔与每分钟进度记录；`stability-test.ps1` 需要先构建 `go build -o data/bin/stability-chain.exe .`，默认测试七小时，另加十分钟收尾上限，日志和资源采样保存至 `data/stability/`。

## 跨机器验收

已提供 [三主机操作步骤](docs/NETWORK_TEST.md) 和 `verify-network.ps1`，以及只读的 `probe --peer ... --peer ...` 命令。真实跨机器测试按用户安排暂缓，不能用同机多端口、交叉编译或脚本已存在来代替实际结果。

## 边界

这是课程实验链：难度固定为三个十六进制零，每块奖励 50；每块最多 100 笔普通交易，额外包含一笔 coinbase。账户模型与 nonce 防止透支和重放。没有自动竞争挖矿、难度调整、手续费或智能合约；课程允许命令触发出块。

交易池和账本一起持久化。节点启动前规范化路径并独占 `<状态文件>.lock`，第二个使用同一状态路径的节点会报错退出；锁由操作系统持有，进程被终止后自动释放。锁文件保留不代表仍被占用，不应手动删除活跃锁文件。Windows 使用不共享文件句柄，Linux/macOS 使用非阻塞 flock；目前运行验收在 Windows 完成。正常退出时等待 HTTP 处理器与后台同步结束后才释放锁。

区块、入池交易和启动读取的状态不允许超过本机时钟两分钟；负时间也会被拒绝。交易池拉取会过滤过远的未来交易，避免它抬高挖矿时间。历史结构和签名重放不读取墙钟，但接收候选链前检查其最新时间。节点时钟需保持合理同步；未来数据在时钟追上后可重新提交。

状态文件先保存一份 v2 JSON 快照，之后追加带前序摘要和校验和的 JSON 事件。正常交易、区块和交易池变化追加写入并 Sync，保存成功后才更新内存缓存；不再每笔重写整条链。分叉切换追加完整检查点并重建缓存及索引。启动时校验并重放事件；仅不完整的最后记录可截断恢复，完整 JSON 的校验错误会报错而不静默丢弃。早期 v2 单快照文件可直接继续使用；写入日志后不能再交给只认识单快照的旧程序。不要用普通单对象 JSON 编辑器重写状态流。

余额、nonce 和交易状态使用缓存或索引；普通出块只验证新增区块。正常缺块追赶先核对共同链头，只取缺少的后缀；分叉仍需完整候选链验证。单条日志事件上限 64 MiB，日志支持自动与手动整理。追加日志及文件锁不等同于完整事务数据库；备份与掉电保证仍取决于文件系统。

节点最多保留 64 个邻居、4096 笔待确认交易，分页追赶最多 100000 个区块。已完成查询基准、重复并发出块与限时三进程测试，结果见报告；尚未进行真实跨机器验收或生产安全审计。未认证 HTTP、明文钱包及低难度 PoW 不构成生产安全方案。
