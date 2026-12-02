# Campus Chain Go 版本

Go 版独立实现账户账本、Ed25519 钱包和签名、固定难度 PoW、分叉恢复、JSON 持久化、HTTP 广播、自动同步和 CLI。只依赖 Go 标准库，区块浏览页面编译进可执行文件。需要 Go 1.22 或更新版本。

## 运行

在本目录运行：

```powershell
go test -v ./...
go build -o ../data/bin/campus-chain.exe .
go run . node --port 9001 --data ../data/go-9001.json --peer http://127.0.0.1:8001
```

或者从本目录执行 `./start-nodes.ps1`，自动构建并启动端口 9001 至 9003 的三个 Go 节点，按 Enter 停止。打开 `http://127.0.0.1:9001/` 查看页面。

钱包与转账命令如下；在另一个终端执行，钱包公钥作为地址：

```powershell
go run . wallet --file ../wallets/go-alice.json
go run . wallet --file ../wallets/go-bob.json
$alice = (Get-Content ../wallets/go-alice.json -Raw | ConvertFrom-Json).address
$bob = (Get-Content ../wallets/go-bob.json -Raw | ConvertFrom-Json).address
go run . mine --node http://127.0.0.1:9001 --address $alice
go run . send --node http://127.0.0.1:9001 --file ../wallets/go-alice.json --to $bob --amount 12
go run . mine --node http://127.0.0.1:9001 --address $alice
go run . balance --node http://127.0.0.1:9002 --address $bob
```

所有 CLI 命令也可通过编译后的可执行文件运行，例如 `../data/bin/campus-chain.exe status`。钱包使用与 Python 相同的 32 字节 Ed25519 私钥种子格式，创建时拒绝覆盖已有钱包。

## 两种实现的兼容范围

两版共享创世块、字段名称、排序后的哈希输入、签名内容、难度、奖励、nonce 和选链规则。Python CLI 可请求 Go 节点；Go CLI 可请求 Python 节点。两版互相接收区块和交易，也可读取同格式的 JSON 账本，但不能让两个进程同时打开一个账本文件。

Go 默认使用 JSON，不直接读写 Python 的 SQLite 文件。保存时在同目录写临时文件、同步文件内容后重命名替换，存储失败时不切换内存账本。不同操作系统对重命名和掉电恢复的保证不同，这不等同于 Python SQLite 版的事务存储。交易池仍不持久化。

Python 与 Go 已统一执行非负有符号 64 位整数边界，并拒绝余额、奖励及 nonce 溢出。账户地址在执行状态时归并为小写，原始区块与签名内容保持不变。两版节点须一起升级，新规则可能拒绝依赖旧整数范围或大小写账户区分的历史。Go 的结构化解码还会拒绝缺失、额外、null 和类型错误的协议字段。未宣称所有异常输入在两种语言中都有相同的错误文案。

手动 `/sync` 遇到本地存储失败会返回 HTTP 503；自动同步记录错误后等待下一轮重试，不再把本地存储失败表示为“没有更长链”。

`explorer.html` 是根目录页面的编译副本；修改页面后应同步副本再构建。未进行 Python 与 Go 的性能基准测试。

## 验证互通

在项目根目录运行：

```powershell
.venv/Scripts/python.exe cross_test.py
.venv/Scripts/python.exe verify.py --with-go
```

混合测试构建 Go 可执行文件，启动一个 Python 和两个 Go 节点，验证双向签名转账、混合挖矿、重放拒绝、Go 重启后的自动同步，以及 Go 保存的账本能被 Python 验证。进程和临时文件在测试结束后清理。

`testdata/python.json` 是 Python 生成的协议样本，使用固定的公开测试种子，绝不用于真实钱包。Go 测试检查其交易哈希、区块哈希、签名和完整链验证，防止两种实现各自通过测试却采用不同的编码规则。
