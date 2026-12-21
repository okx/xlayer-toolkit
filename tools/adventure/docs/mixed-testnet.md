# X Layer 测试网混合压测

从工具目录 `tools/adventure` 运行。仅用于链 1952 的专用测试账户。预编译由链提供，初始化命令会在链上部署两份 PQAccount 并注册测试公钥。现有 devnet 命令和单算法的 pqaccount.json 仍可独立使用。

## 准备

在仓库根目录执行 `git submodule update --init tools/adventure/third_party/xlayer-sdk`，然后在工具目录执行 `go build -o ./adventure .`。

首次初始化需要 PATH 中有 OpenSSL。默认只需通过运行环境提供以下两项，命令行、配置和日志中不填写实际值。

| 环境变量 | 用途 |
|---|---|
| XLAYER_TESTNET_RPC | 支持 HTTP(S)、批量查询、pending nonce、eth_getBlockReceipts 的测试网入口 |
| XLAYER_DEPLOYER_KEY | 专用测试网 rich 账户。负责出资和部署，在 init、check 和 bench 时还用于解锁本地账户缓存。不会作为压测发送方 |

### 自动准备压测账户

`stability.testnet.accountSource` 默认为 `generated`。首次 `stability-init` 校验链 ID 后，使用 OpenSSL 为选定区间生成独立账户。无需配置 `XLAYER_BENCH_ACCOUNTS`，之前设置的同名变量会被忽略。保留 `accounts=5000` 和 `accountOffset="0:20"` 时只生成 20 个账户。未指定区间则选择全部账户。

账户缓存为 `testdata/artifacts/mixed-1952.json.accounts.enc`，权限为 0600。程序从 rich 账户签名材料和随机盐通过 HKDF-SHA256 派生加密密钥，使用 AES-GCM 加密并校验缓存。首次生成后重新读取验证，随后才会向这些地址转账。重复 init、只读预检和压测均复用这批账户。

请妥善保留加密缓存、部署清单以及原 rich 账户的访问权限。**仅有 rich 账户无法找回随机生成的账户。** 缓存损坏、解锁失败、区间改变或已有部署却缺少缓存时会停止。更换账户规模请在独立工作目录初始化，避免覆盖原部署。不要并发使用相同账户。

已使用外部账户完成部署的旧配置，可显式设置 `stability.testnet.accountSource` 为 `environment`，按原顺序提供 `XLAYER_BENCH_ACCOUNTS` 和可选编号分段。此模式不会生成账户，已完成部署后执行 check 和 bench 无需 rich 账户。

## 仅运行 ML-DSA-65

使用 `testdata/config-ml-dsa-65.json`，或将 `stability.testnet.mix` 设为 `{"ml-dsa-65":1}`。只要其余权重均为零或省略，init 就只准备原生币余额、ML-DSA PQAccount 和公钥。此模式不需要 Gasless 参数、ERC-20、AMM 或 SLH-DSA，也不预留 AMM 流动性。示例选择 20 个账户，目标为每秒 1 笔，最多 60 秒或 60 笔。

```sh
./adventure stability-init -f testdata/config-ml-dsa-65.json
./adventure stability-bench -f testdata/config-ml-dsa-65.json --check
./adventure stability-bench -f testdata/config-ml-dsa-65.json --output testdata/artifacts/ml-metrics
```

已完成的混合部署可以直接使用相同账户范围和公钥数量执行 ML 单项测试。仅完成 ML 初始化的清单不能直接用于多业务压测。保留原目录，另选独立工作目录做完整初始化。测试网单批请求最多 10 条。

### 100 和 1000 TPS 的并发配置

| 配置文件 | 目标 TPS | 时长 | 交易上限 | 并发 RPC 上限 | 未决交易上限 |
|---|---:|---:|---:|---:|---:|
| `testdata/config-ml-dsa-65-100tps.json` | 100 | 300 秒 | 30,000 | 2 | 300 |
| `testdata/config-ml-dsa-65-1000tps.json` | 1000 | 300 秒 | 300,000 | 20 | 3,000 |

两档共用区间 `0:3000`。在没有旧部署的独立工作目录中，使用 100 TPS 配置运行一次 stability-init。3000 个空账户按示例共需补款 6 个原生币，另需支付部署和分发费用。不要删除旧的 20 户缓存。换档时不需要重新部署，但需要检查余额和当前气价，示例 0.023 Gwei 来自之前的测试窗口。

```sh
./adventure stability-init -f testdata/config-ml-dsa-65-100tps.json
./adventure stability-bench -f testdata/config-ml-dsa-65-100tps.json --check
./adventure stability-bench -f testdata/config-ml-dsa-65-100tps.json --output testdata/artifacts/ml-100
```

检查上一轮的 summary.json 和未决记录后，再单独执行高档位。

```sh
./adventure stability-bench -f testdata/config-ml-dsa-65-1000tps.json --check
./adventure stability-bench -f testdata/config-ml-dsa-65-1000tps.json --output testdata/artifacts/ml-1000
```

顶层 `concurrency` 控制同时等待响应的提交请求数，省略或为 0 时使用 1，最大 64。`maxBatchSize` 限制每个请求的交易数，测试网最多 10 笔。`stability.maxPending` 限制已提交且尚未处理回执的交易数。以 1000 TPS 为例，正常每 100 毫秒发 10 批，每批 10 笔。20 个并发名额允许上一轮请求仍在等待响应。实际速率还受 RPC 延迟、签名速度和区块容量限制。

每轮发送前，主循环统一分配账户、检查预算、写入未决快照。收到拒绝、超时或哈希不匹配后停止新提交，等已发请求返回再核对回执。通过 `go test ./bench -run '^$' -bench '^BenchmarkMixedDispatch$' -benchtime=1x` 可在本地模拟 HTTP 接收端测试发送路径，无需 RPC 或资金。该测试不包含链上执行或出块。

## 混合模式初始化和验证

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

- 全局固定速率取 stability.initialTPS，不能超过 maxTPS。默认 1 TPS，最多 300 秒或 300 笔。每次修改速率后独立运行，先检查上一轮结果。不要沿用独立压测的 targetTPS。每 100 毫秒按实际经过时间补充全局发送额度，每个账户最多有一笔交易等待回执。多个 RPC 批次共享额度。
- testnet.mix 按笔数随机抽样，普通 ERC-20 和 AMM 各占 25%，两种 Gasless 和两种 PQ 各占 12.5%。权重为零或省略可停用该项。除纯 ML-DSA-65 模式外，初始化会准备两套 PQ、ERC-20 和 AMM。仅两种 Gasless 使用零价。
- initLimit 和 runLimit 按每笔 value、gasLimit × gasPrice 和 l1ReservePerTx 预留。L1 预留是估计，无法保证实际总费用绝对不超限。先按环境校准。部署预算跨续跑保留，压测预算每次启动重置。压测期间不会自动补款。
- Ctrl-C 停发并收集回执。错误、重组或区块长时间不推进也会停发。测试网不会自动重新广播压测交易。遇到未决哈希，检查清单同目录下的 mixed-1952.json.pending，核对回执与账户 nonce 后再恢复。
- JSONL 的 start.kinds 对应 block 和 stop 的 counts 下标。refill 为兼容保留项。核对各类 submitted、successful、failed、gasUsed、calldataBytes、延迟总和与最大值，确认 stop.remaining 为零。submitted 包含不确定的提交，不能视为上链成功。共享网络的区块利用率仅供观察。

## 实时 TPS 与离线汇总

运行中约每 10 秒显示一次最近窗口内的发送 TPS、成功确认 TPS 和累计成功、失败、未决数。每个窗口按实际经过的时间计算。结束时终端打印总览，同时将 `summary.json` 原子写入本轮 `--output` 目录。建议每轮使用单独目录。

- `submittedTPS` 按唯一业务交易的首次提交数除以发压时长计算，含结果不确定的提交。重试和原生币补款不计入。
- `confirmedTPS` 按通过业务校验的成功笔数除以总时长计算，总时长包括停止发压后等待回执的时间。`targetTPS` 为最后一次记录的目标速率。
- `successRatePercent` 的分母为成功加失败，未决单列。延迟从首次发送到程序观察到回执，包含失败回执。P95 和 P99 使用毫秒向上取整的累计直方图和最近秩算法。平均 Gas 按已收到回执的笔数计算。
- `byKind` 保留各类累计计数。补款只在分项中列出。没有已决交易时，成功率、平均延迟和平均 Gas 为 null。

SSH 中断后可在日志所在机器运行以下命令，不需要 RPC、账户或配置文件。它只读取目录内最新一次运行的 JSONL 指标并重建 summary.json，不发交易，也不查询链上回执。

```sh
./adventure stability-summary --output testdata/artifacts/ml-metrics/10tps-20261221-153351
```

没有 stop 记录时，状态为 incomplete，统计截至最后一条完整快照。completed 表示正常结束，failed 表示停止时有错误、失败或未决交易。旧日志缺少发送结束时间时，两项 TPS 都按已记录的总时长计算。旧日志不含分位数时，终端显示 N/A，JSON 对应值为 null。多次使用同一个目录时，仅汇总最新会话。
