# P3 证据风险定向闭环复审（2026-12-16）

## 快照与范围

只复核上一轮 P3-01 与 retryPersist 两项待证据风险；未修改源码、Git、既有报告或构建产物。工作树仍为未提交 WIP。

| 项目 | 审前 | 审后 |
| --- | --- | --- |
| HEAD | `419b9e9e22853d1b95117324bdb0984d0b9610c9` | 相同 |
| tree | `6cc2a92be798474097c3ed53350ee3d12b6619eb` | 相同 |
| qa-source-v1 | `5d2f2c461b0034bd063334ffd7699ae851ccad02c99f4d04cbeaba90cee4866c` | 相同，548 文件，missing=0 |
| 两个风险文件 diff SHA-256 | `e44168f1594b68ac547ae2515d9d13b6640c97792953bbc276c415504569c9a2` | 相同 |

`git status` 审前审后均为既有 WIP 清单加本报告；相对基线的变更路径中，除既有两个测试文件外没有额外文件。生产源码与上一轮相同；此次审查没有发现新的生产代码修改。

## 两项风险结论

- **P3-01：CLOSED（限定为测试声明准确性与单元覆盖）。** 已拆为 `TestRecordRefreshFailureReturnsStoreErrorWhenDBClosed` 和 `TestDownloadRefreshFailurePreservesOriginalErrorCode`。两者注释均明确不覆盖完整 `refreshSubscriptionLocked` 路径，解释 Store 缺少 seam；不再把两项单测暗示为 handler 集成测试。当前没有误导性覆盖声明。完整交错场景仍无集成证据，但它已被明确记作技术限制，不再是原先的“测试名/注释夸大”风险。
- **retryPersist：CLOSED（指定交互断言已补齐）。** 200/409/503 均用 deferred 响应控制请求生命周期；三例均确认 POST `/api/v1/runs/run_pending/retry` 已发出，200 明确断言恰好一次并核对方法/路径。三例在等待期间断言“保存中…”且按钮 disabled。200 响应后 pending 提示/重试按钮消失；409/503 断言具体服务端错误文本、pending 提示保留、重试按钮恢复可用。成功例通过 mock `state.runs` 更新响应并断言 UI pending 消失，符合本测试结构。

## 剩余风险与门禁

成功例没有单独断言随后 GET `/api/v1/runs` 的调用次数或结果进入列表缓存；409/503 断言请求已发出，但未像 200 一样显式断言恰好一次。它们是较低等级的断言完整性改进项，不阻止上述两项原 P3 关闭，也未发现重复请求的实际迹象。建议后续补充 GET 刷新及失败场景请求计数。

**结论：两项指定 P3 均 CLOSED；代码批次仍可进入候选验证。** 这不是正式发行批准；全量门禁、真实 Electron、Windows 实机、签名公证及 VoiceOver/NVDA 等未在本轮范围内，也未因此关闭。

## 验证

- `git diff --check`：通过。
- `gofmt -d engine/internal/api/subscription_errors_test.go`：无差异。
- ESLint（`frontend/src/pages/runs-page.test.tsx`）：通过。
- `tsc -p frontend/tsconfig.json --noEmit`：通过。
- `cd engine && go test -count=1 ./internal/api`：通过，6.107s，0 失败。
- `vitest run frontend/src/pages/runs-page.test.tsx`：通过，41/41。
- qa-source-v1、HEAD/tree 与两文件差异哈希审前审后相同；审查期间未发现源码/Git变化。
