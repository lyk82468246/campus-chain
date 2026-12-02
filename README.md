# Campus Chain：校园积分教学区块链

从零实现账户模型、Ed25519 签名交易、固定难度 PoW、节点广播、有效最长链选择和磁盘持久化。每个节点运行在独立进程中，共享确定的创世块，不依赖以太坊或其他现有链。

另提供独立的 [Go 实现](go/README.md)，可与 Python 节点组成混合网络。Go 使用标准库及 JSON 存储；Python 默认使用 SQLite。两版共享交易与区块协议，并有双向互通测试。

## 安装与运行

需要 Python 3.12+。在本项目目录的 PowerShell 中运行：

```powershell
python -m venv .venv
.venv/Scripts/python.exe -m pip install --index-url https://pypi.org/simple -r requirements-lock.txt
./start-nodes.ps1
```

脚本启动三个后台节点，保持窗口运行，在另一个终端操作。按 Enter 停止节点。也可单独运行：

启动后用浏览器访问 `http://127.0.0.1:8001/` 查看区块浏览器。页面展示区块详情、待确认交易、账户余额和邻居列表，并支持填入公钥地址挖矿及手动同步。每 3 秒刷新数据，区块详情可展开查看。

```powershell
.venv/Scripts/python.exe node.py --port 8001 --data data/node-8001.sqlite3 --peer http://127.0.0.1:8002
```

## 转账演示

自动完成三节点完整演示：

```powershell
.venv/Scripts/python.exe demo.py
```

演示自动检查伪造签名、透支、交易重放、转账确认和离线恢复。结果、节点日志及数据库保存在新的 `data/demos/` 子目录；使用动态端口，结束后自动关闭节点，不影响已有账本。也可用 `--output 新目录` 指定输出位置，已有目录不会被覆盖。

在项目目录打开另一个 PowerShell：

```powershell
$py = '.venv/Scripts/python.exe'
& $py cli.py wallet wallets/alice.json
& $py cli.py wallet wallets/bob.json
$alice = (Get-Content wallets/alice.json -Raw | ConvertFrom-Json).address
$bob = (Get-Content wallets/bob.json -Raw | ConvertFrom-Json).address
& $py cli.py mine $alice
& $py cli.py send wallets/alice.json $bob 12
& $py cli.py mine $alice
& $py cli.py --node http://127.0.0.1:8002 balance $bob
& $py cli.py --node http://127.0.0.1:8003 status
```

Alice 两次挖矿共获 100 积分，转出 12，余额 88；Bob 余额 12。公钥十六进制字符串直接作为地址。私钥保存在本地钱包文件中，签名也在客户端完成；钱包文件以明文保存，不要使用真实资产密钥，不能提交至 Git。

## HTTP 接口

| 方法 | 路径 | 内容 |
|---|---|---|
| GET | `/status` | 高度、链头、规则和配置的邻居 |
| GET | `/` | 中文区块浏览页面 |
| GET | `/explorer` | 一致快照：含哈希的区块、交易池及协议配置 |
| GET | `/chain` | 完整区块链 |
| GET | `/pending` | 待确认交易 |
| GET | `/accounts/{address}` | 已确认余额、可用余额、账户 nonce |
| POST | `/transactions` | 已签名交易，验证后向邻居广播 |
| POST | `/mine` | `{"miner":"公钥地址"}`，同步执行挖矿 |
| POST | `/sync` | 从配置的邻居拉取并验证链 |
| POST | `/receive-transaction` | 邻居接收交易，不再次广播 |
| POST | `/receive-chain` | 邻居接收并验证候选链 |

账户 nonce 从 0 开始，每次转账递增。CLI 自动查询包含待确认交易的 `next_nonce`。同一块内按交易顺序检查余额，挖矿奖励在所有交易之后发放。创世块无预分配；先挖矿获得积分。

## 规则与结构

- `chain.py`：确定性 JSON 编码、SHA-256、签名、状态转换、挖矿与链验证。
- `storage.py`：SQLite 事务存储，整条候选链写入成功后才更新内存状态。
- `migrate.py`：校验旧 JSON 账本并迁移至新的 SQLite 数据库。
- `node.py`：标准库 HTTP 服务；仅监听本机，邻居通过启动参数配置。
- `cli.py`：本地钱包、签名和节点操作。
- `test_chain.py`：伪造签名、重放、透支、历史篡改、持久化、分叉恢复测试。
- `test_storage.py`：数据库重启恢复、写入失败回滚、迁移保护和损坏检测。
- `smoke_test.py`：真实启动三个进程，验证广播、转账和断线重连。

固定难度为哈希开头 3 个十六进制零，每块奖励固定为 50，每块最多 100 笔交易。所有有效块具有相同目标，因此按链长选择即可比较累计工作量；同长链保留本地分支。切换到更长链时重算状态，并尝试把孤块交易放回交易池。

两版的协议整数统一为非负有符号 64 位范围（最大 `2^63-1`）；金额至少为 1，交易的账户 nonce 必须小于最大值，以便安全递增。余额累加及矿工奖励溢出会被拒绝。

账户按公钥十六进制的小写形式记账和查询，大小写表示同一账户。钱包签名及新挖区块会使用小写地址；接收旧数据时保留原交易与区块内容，用原始内容验证签名和哈希，仅在执行状态时归并地址。升级不会重写旧账本。

这些规则属于共识规则，两种实现的全部节点应同时升级。旧账本会在启动时重新验证；超范围整数或依赖大小写区分账户的旧历史可能被新规则拒绝，应保留原账本并先在副本上验证。

```powershell
.venv/Scripts/python.exe -m unittest -v
.venv/Scripts/python.exe smoke_test.py
.venv/Scripts/python.exe verify.py
```

`verify.py` 顺序运行单元测试、三节点集成测试和完整演示，任一失败返回非零退出码。实验原理见 [实验报告](docs/REPORT.md)，现场讲解顺序见 [答辩说明](docs/DEFENSE.md)。

## 已知边界与后续计划

默认数据文件现在为 SQLite。启动脚本会在旧 `data/node-8001.json` 等文件存在、对应 `.sqlite3` 不存在时自动校验并迁移，保留旧文件；迁移后只更新新数据库。已有数据库不会被迁移工具覆盖。也可以手动迁移：

```powershell
.venv/Scripts/python.exe migrate.py data/node-8001.json data/node-8001.sqlite3
```

请先停止使用源账本的节点，再进行迁移。继续显式指定 `--data ...json` 时仍使用旧 JSON 存储。SQLite 启动时重建并验证余额与 nonce；写入候选链在同一个事务中完成，异常时回滚原账本。当前为小规模教学实现，每次替换整个区块表，尚未做增量写入和状态索引。

这是教学原型：低难度不能抵御攻击；没有手续费、难度调整、智能合约、账户密钥加密和生产级网络防护。一个数据文件只能由一个节点进程使用。交易池不持久化，重启后需重新提交未确认交易。

广播发送给直接配置的邻居，不做全网泛洪；演示使用全连接三节点。默认每轮等待 3 秒后自动向邻居同步链，离线节点恢复后可自动追赶；`--sync-interval 0` 关闭自动同步，`/sync` 可随时手动触发。尚无自动发现。挖矿提交使用完整链广播，适合小规模实验。尚无未来时间戳上限，协议在教学环境中假设合理的本机时钟。链切换时按原顺序尝试恢复交易，复杂跨账户依赖可能需要客户端重新提交。

已提供实验报告与一键演示流程，正式提交前需对照课程评分表并补充个人信息。已验证版本可用 `requirements-lock.txt` 安装固定依赖。
