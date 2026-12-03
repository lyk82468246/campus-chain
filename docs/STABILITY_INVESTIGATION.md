# 七小时长测失败排查

## 结论

计划七小时的本机三节点验证未通过。2026-12-02 23:05:53 启动，2026-12-03 01:46:59 因 `/mine` 返回 HTTP 503 退出，实际运行 9666.53 秒（约 2 小时 41 分钟），未超过八小时。测试不是超时结束。

已定位到持久化失败路径，但原始日志没有保留底层操作系统错误，无法进一步确认当时究竟是打开、写入还是同步失败。Windows 文件共享冲突已在受控测试中复现同样的 HTTP 症状，是候选原因；不能据此认定原故障由 WPS、杀毒软件或某个具体进程导致。未修改重试策略，也未重新启动七小时测试。

## 原始证据

原始目录：`data/stability/20261202-230553/`，未修改原始账本。`completion.json` 为 FAIL，退出码 1；`stderr.log` 只有 `HTTP 503: {"error":"storage unavailable; state was not updated"}`，缺少具体原因。

测试二进制 SHA-256 为 `60AFD4B9B7A8342EB837E4418D5B16F413171B02B6E7293D43CBB74F63405BF9`。基于提交 `212e1e1` 加当时未提交的间隔、进度记录支持构建，版本信息见 `run.json`。

三份最终账本字节完全一致，SHA-256 均为 `7BA226E4282D35375D18CCC6CB6C2D748ABB20E0C7A7C66EC4EEC66EE714114F`。初始快照高度 9215，之后有 65 条有效区块事件，最终高度 9280，即长测阶段增加 9277 个块。最后每分钟进度记录的高度是 9224；最终账本比这条记录更新。

根据轮流出块顺序，下一个请求应发送给 node-1，尝试高度 9281。此时 65 条事件、约 58 KiB 追加数据均低于自动整理门槛（1024 条或 16 MiB），因此该次失败不是自动快照替换触发的。普通追加路径包括打开文件、定位和读取末字节、写入、Sync；原始错误未保留，不能在这些步骤中进一步区分。

失败前最后资源采样：四个进程工作集分别约 18.4、33.3、34.2、35.0 MiB，测试目录约 18.5 MB。检查 01:44 至 01:49 的 Windows System 日志，未查到警告、错误或严重事件；这不能排除瞬时文件共享冲突或其他文件操作失败。

## 复现和恢复检查

1. 将三份原始账本分别复制到临时目录，使用 `NewBlockchain` 完整验证快照、日志摘要、区块及状态，均在高度 9280 成功恢复。
2. 每份副本继续出块 100 个，手动整理，再次加载；均成功恢复至高度 9380。原始文件未被用于写入。
3. Windows 受控测试用不共享句柄占用账本：普通追加报 Windows 错误 32（sharing violation），HTTP 返回同样的 503，内存和磁盘状态均不改变。释放句柄后出块和重启恢复成功。
4. 另用允许读写但禁止替换的句柄测试快照整理：替换失败，原日志仍可追加，释放句柄后整理成功。它证明文件共享模式会影响不同操作，但与原故障不在整理门槛这一事实分开看待。

## 诊断改动

持久化错误现在记录具体操作、目标路径及底层原因，包含追加失败后的回退错误。HTTP 503 内容保持原样，详细路径只进入节点日志。新增 Windows 回归测试覆盖文件共享冲突、错误记录及失败后的继续写入。

诊断改动的 `go vet ./...`、全套 `go test ./...` 和构建通过。三秒三节点回归演示（200 ms 出块间隔）通过，新增 13 个块、最终高度 16，结果目录为 `data/course-v2/demos/run-2219791052/`。这些结果仅验证诊断改动与短时基本流程。

后续若重新进行长测，应使用这份诊断构建，保留节点日志；若再次发生 503，即可确定操作和 Windows 错误。一次成功的短时恢复不能替代七小时长测通过。

## 官方资料交叉核查（2026-12-03）

微软 [CreateFile 文档](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-createfilea) 明确规定：已有句柄的共享模式与后续请求不兼容时，打开失败并返回 ERROR_SHARING_VIOLATION；已有句柄即使只有读取权限，若未允许 FILE_SHARE_WRITE，仍会阻止后来请求写入权限的打开。ERROR_SHARING_VIOLATION 的数值为 32，见 [Windows 错误码](https://learn.microsoft.com/en-us/windows/win32/debug/system-error-codes--0-499-)。

本机 Go 1.27.3 的 `src/syscall/syscall_windows.go` 确认：`os.OpenFile(..., O_RDWR, ...)` 经 syscall.Open 请求 GENERIC_READ | GENERIC_WRITE，共享标志为 FILE_SHARE_READ | FILE_SHARE_WRITE。当前追加流程每块重新打开文件，因此可能与外部临时打开产生竞争。设置本方的共享标志无法撤销其他句柄不允许写入的限制。FILE_SHARE_DELETE 关系到删除/改名，不是解决普通追加共享冲突的充分条件。

Go 官方工具链的 [robustio 实现](https://go.dev/src/cmd/internal/robustio/robustio_flaky.go) 对部分可重试文件操作采用约两秒上限的退避；本机 `src/cmd/internal/robustio/robustio_windows.go` 将 ACCESS_DENIED、FILE_NOT_FOUND、SHARING_VIOLATION 归为可能短暂的错误。Go 的 [官方修复记录](https://go.googlesource.com/go/+/093049b3709eda7537ece92a2991918cf53782d6) 也记录了其他进程（如杀毒软件）打开文件导致 Windows 改名失败的情况。这支持存在短暂文件占用这一机制，但改名案例不能直接证明本次追加失败的原因。

`Sync` 也不能排除：本机 Go 的 Fsync 调用 FlushFileBuffers；微软 [FlushFileBuffers 文档](https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-flushfilebuffers) 说明失败需读取具体系统错误。原始通用 503 并不能区分打开失败和同步失败。

依据上述资料补充只读观察者测试：用 GENERIC_READ + FILE_SHARE_READ 打开账本时，追加稳定返回错误 32；加入 FILE_SHARE_WRITE 后追加成功。两种情况释放句柄并重新加载均正常。该对照比独占锁更接近普通读取程序的共享冲突机制，但未实际模拟 WPS 的内部实现，也未证明其打开参数。

下一次定位应保留错误操作和系统错误码，必要时用微软 [Process Monitor](https://learn.microsoft.com/en-us/sysinternals/downloads/procmon) 按本次测试目录过滤全部进程的文件事件，将失败操作与其他进程打开/关闭记录关联；不要只过滤节点进程，否则会丢掉外部占用线索。使用过滤和大小限制，避免长时间全系统跟踪产生巨量日志。微软 [Handle](https://learn.microsoft.com/en-us/sysinternals/downloads/handle) 可用于查当前打开者，但事后快照容易错过短暂占用，不能回溯原故障。

当前优先假设是外部短暂文件访问冲突，具体进程未知。可用同一构建在云盘路径和普通本地临时目录做对照以收集证据；一次在本地通过并不能独立证明云盘是原因。确认系统错误后，可仅对尚未写入任何数据的文件打开操作增加限时重试；不能直接重发整个挖矿请求或盲目重做可能已部分写入的追加。此次联网排查没有修改持久化重试行为。
