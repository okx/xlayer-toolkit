# X Layer 测试网混合压测

从工具目录 `tools/adventure` 运行。仅用于链 1952 的专用测试账户。预编译由链提供，初始化命令会在链上部署两份 PQAccount 并注册测试公钥。现有 devnet 命令和单算法的 pqaccount.json 仍可独立使用。

## 准备

在仓库根目录执行 `git submodule update --init tools/adventure/third_party/xlayer-sdk`，然后在工具目录执行 `go build -o ./adventure .`。

通过运行环境注入以下变量。不要把值放入 JSON、命令行、终端记录或报告。

| 环境变量 | 用途 |
|---|---|
| XLAYER_TESTNET_RPC | 支持 HTTP(S)、批量查询、pending nonce、eth_getBlockReceipts 的测试网入口 |
| XLAYER_DEPLOYER_KEY | 首次部署或恢复未完成部署时使用的独立测试账户。压测不需要 |
| XLAYER_BENCH_ACCOUNTS | 按固定顺序、以空白分隔的测试账户签名材料，每项为十六进制。可分段注入 XLAYER_BENCH_ACCOUNTS_1、XLAYER_BENCH_ACCOUNTS_2 等，按数字连续读取 |

所有段合计应与 accounts 一致。若运行环境限制变量总大小，可只注入所选账户，并相应调整 accounts 和 accountOffset。示例使用 5000 个输入中的前 1499 个，区间为 [0,1499)。不要与其他压测进程共用所选账户。文件锁仅保护同一工作目录的混合命令。

## 初始化和验证

先核对 testdata/config-mixed.json 的金额和费率。示例按 1 Gwei 发送普通交易，每个账户原生币目标为 0.002 ETH，1499 个空账户共需 2.998 ETH，另为建池准备 1 ETH 以及部署和分发手续费。ETH 是工具的金额单位。只在测试网窗口和预算允许时执行以下第一条命令，它会广播交易。

```sh
./adventure stability-init -f testdata/config-mixed.json
./adventure stability-bench -f testdata/config-mixed.json --check
```

初始化先检查 Gasless 白名单的 selector、spender 与 gas 上限，以及两种预编译的有效和无效签名响应。再按余额缺口批量补款、部署并分发独立 ERC-20、部署 Uniswap v4 测试池和路由、注入流动性、分发 ADV 并设置授权，最后分别部署 ML-DSA-65 和 SLH-DSA-SHA2-128s 的 PQAccount。

部署清单位于 `testdata/artifacts/mixed-1952.json`。每笔交易发送前记录哈希和参数，中断后保持工作目录、账户顺序、部署者、补款目标和公钥数量不变，重跑 init 核对回执并继续。已完成时只重新验证，不会补充后续消耗。发生回滚或哈希冲突时先核对链上状态，保留清单，不要删除后盲目重跑。

`--check` 不广播。它校验部署、账户余额与授权、未决 nonce、区块回执接口和启用场景的 gas 估算。Gasless 使用零金额 Transfer 与零额度 Approve，已有非零授权会阻止运行。模拟不能保证交易池接纳，首轮应核对真实回执。

## 运行与停止

```sh
./adventure stability-bench -f testdata/config-mixed.json --output testdata/artifacts/metrics
```

- 全局固定速率取 stability.initialTPS，不能超过 maxTPS。默认 1 TPS，最多 300 秒或 300 笔。每次修改速率后独立运行，先检查上一轮结果。不要沿用独立压测的 targetTPS。每 100 毫秒最多发一批，每账户最多一笔在途，实际吞吐取决于 RPC、回执速度和账户数。
- testnet.mix 按笔数随机抽样，普通 ERC-20 和 AMM 各占 25%，两种 Gasless 和两种 PQ 各占 12.5%。权重为零或省略可停用该项。初始化始终准备两套 PQ、ERC-20 和 AMM。仅两种 Gasless 使用零价。
- initLimit 和 runLimit 按每笔 value、gasLimit × gasPrice 和 l1ReservePerTx 预留。L1 预留是估计，无法保证实际总费用绝对不超限。先按环境校准。部署预算跨续跑保留，压测预算每次启动重置。压测期间不会自动补款。
- Ctrl-C 停发并收集回执。错误、重组或区块长时间不推进也会停发。测试网不会自动重新广播压测交易。遇到未决哈希，检查清单同目录下的 mixed-1952.json.pending，核对回执与账户 nonce 后再恢复。
- JSONL 的 start.kinds 对应 block 和 stop 的 counts 下标。refill 为兼容保留项。核对各类 submitted、successful、failed、gasUsed、calldataBytes、延迟总和与最大值，确认 stop.remaining 为零。submitted 包含不确定的提交，不能视为上链成功。共享网络的区块利用率仅供观察。
