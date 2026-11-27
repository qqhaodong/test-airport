import path from 'node:path'

/**
 * Task 10 attempt2（Qoder revise P3）：pnpm smoke 的输出路径决策点。
 *
 * 此前截图/JSON 固定写 docs/evidence/、userData 固定写 .dev-data/——每次
 * 门禁都重写已跟踪的历史证据（15 个文件）并留下 57 个运行时文件进提交指纹。
 * 现在默认全部进 build/（产物目录），环境变量可重定向到项目外：
 *   - SMOKE_EVIDENCE_DIR：截图与 JSON 摘要目录（官方验收指向项目外）；
 *   - SMOKE_USER_DATA：Electron userData（含引擎数据目录）。
 * docs/evidence 与 .dev-data 不再是 smoke 的输出目标；历史文件保留不删。
 * 注意：刻意不读 IPCHECK_SMOKE_OUT/JSON 作为输出决策——输出文件名由本模块
 * 固定，防止调用方把输出再指回产品树；smoke 断言与产品行为（主进程
 * IPCHECK_SMOKE 链路）不变。
 */
export function resolveSmokePaths(env, root) {
  const evidenceDir = env.SMOKE_EVIDENCE_DIR
    ? path.resolve(env.SMOKE_EVIDENCE_DIR)
    : path.join(root, 'build', 'smoke-evidence')
  const userData = env.SMOKE_USER_DATA
    ? path.resolve(env.SMOKE_USER_DATA)
    : path.join(root, 'build', 'smoke-user-data')
  return {
    evidenceDir,
    userData,
    screenshot: path.join(evidenceDir, 'm0-overview.png'),
    report: path.join(evidenceDir, 'm0-overview.json'),
  }
}
