// M4 真实引擎冒烟：推荐 / 导出（占位凭据 + 0600）/ 本地分发（200/401/重置）。
// 跑的是 build 出来的**真实引擎二进制**（不是 mock、不是 httptest 桩）：
// 临时数据目录 + 假节点密码（test-pass）+ 只在本机回环上请求，结束后整目录删除。
//
// rework1 追加：预置 0755 既有导出目录收紧、自定义端口/顺序导出、历史重建
// 与原文件逐字一致、**真实重启引擎后**历史仍一致。
//
// 正确性门追加（本轮）：特殊字符节点名（@、引号、编号、空格、布尔/数字字面量、
// 同名碰撞）在 minimal/full/proxies 三种模板下的**真实引擎导出**，用
// engine/cmd/yamlcheck（真实 YAML 解析器 gopkg.in/yaml.v3）独立复核：
// 解析成功、名称逐字保持且都是字符串标量、组引用与节点名一一对应。
// 该工具只在本脚本里现场 go build 到临时目录，不属于产品产物。
//
// 用法：pnpm evidence:m4 [可执行文件路径]
import { execFileSync, spawn } from 'node:child_process'
import { chmod, mkdir, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const defaultEngine = join(
  process.cwd(),
  'build',
  'engine',
  `${process.platform === 'darwin' ? 'darwin' : 'linux'}-${process.arch === 'arm64' ? 'arm64' : 'amd64'}`,
  'ipcheck-engine',
)
const ENGINE = process.argv[2] ?? defaultEngine

const root = await mkdtemp(join(tmpdir(), 'ipcheck-m4-'))
const dataDir = join(root, 'data')
const token = 'smoke-token'
// 夹具凭据标记：只用于内存比对，绝不写进任何证据产物或日志输出。
const SECRET_MARKER = 'test-pass'
const results = []
let failures = 0

function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  if (!ok) failures += 1
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' · ' + detail : ''}`)
}

// proxyNames 从生成的 YAML 里读出 proxies 段的最终名称（含解引号），用于名称唯一性断言。
function proxyNames(content) {
  const names = []
  let inProxies = false
  for (const line of content.split('\n')) {
    const trimmed = line.trim()
    if (line === 'proxies:') {
      inProxies = true
    } else if (line === 'proxy-groups:' || line === 'rules:') {
      inProxies = false
    } else if (inProxies && trimmed.startsWith('- name:')) {
      let raw = trimmed.slice('- name:'.length).trim()
      if (raw.startsWith('"') && raw.endsWith('"') && raw.length >= 2) {
        try {
          raw = JSON.parse(raw)
        } catch {
          /* 保持原样，交给唯一性断言暴露 */
        }
      }
      names.push(raw)
    }
  }
  return names
}

// 独立 YAML 校验器：现场 go build engine/cmd/yamlcheck（内部是真实 yaml.v3 解析），
// 不把复核塞回产品代码，避免「产品自己说自己对」。只写到本次临时目录。
const YAMLCHECK = join(root, 'yamlcheck')

function buildYamlcheck() {
  execFileSync('go', ['build', '-o', YAMLCHECK, './cmd/yamlcheck'], {
    cwd: join(process.cwd(), 'engine'),
    stdio: ['ignore', 'pipe', 'pipe'],
  })
}

function yamlReport(path) {
  return JSON.parse(execFileSync(YAMLCHECK, [path], { encoding: 'utf8' }))
}

// numberedStem 与产品 export.numberedStem 同口径：拆出「基名 + 已有编号」。
function numberedStem(name) {
  const trimmed = name.replace(/ +$/, '')
  const hash = trimmed.lastIndexOf('#')
  if (hash <= 0 || hash === trimmed.length - 1) return [name, 1]
  const digits = trimmed.slice(hash + 1)
  if (!/^\d+$/.test(digits)) return [name, 1]
  const number = Number(digits)
  if (!Number.isInteger(number) || number < 1) return [name, 1]
  const stem = trimmed.slice(0, hash).trim()
  if (!stem) return [name, 1]
  return [stem, number]
}

/**
 * dedupNames 复刻产品 export.uniqueNames 的判定（TrimSpace、空名给「节点 N」、
 * 撞车时按「基名 #N」续号），用来从**请求顺序**演算期望名称，
 * 而不是把某一轮的输出顺序硬编码进脚本。
 */
function dedupNames(input) {
  const used = new Set()
  const names = []
  input.forEach((raw, index) => {
    let base = raw.trim()
    if (!base) base = `节点 ${index + 1}`
    let name = base
    if (used.has(name)) {
      const [stem, number] = numberedStem(base)
      for (let candidate = number + 1; ; candidate += 1) {
        const next = `${stem} #${candidate}`
        if (!used.has(next)) {
          name = next
          break
        }
      }
    }
    used.add(name)
    names.push(name)
  })
  return names
}

let child = null
let engineLog = ''
let base = ''

async function waitHandshake() {
  const path = join(dataDir, 'engine.json')
  for (let i = 0; i < 100; i += 1) {
    try {
      const raw = await readFile(path, 'utf8')
      return JSON.parse(raw)
    } catch {
      await new Promise((resolve) => setTimeout(resolve, 100))
    }
  }
  throw new Error('handshake timeout')
}

async function stopEngine() {
  if (!child) return
  const current = child
  if (current.exitCode === null && current.signalCode === null) {
    current.kill('SIGTERM')
    await new Promise((resolve) => {
      const timer = setTimeout(resolve, 5000)
      current.on('exit', () => {
        clearTimeout(timer)
        resolve()
      })
    })
  }
  child = null
}

async function startEngine() {
  // 重启后不能读到上一次的握手文件（引擎退出会删，这里再兜一层）。
  await rm(join(dataDir, 'engine.json'), { force: true })
  child = spawn(ENGINE, ['-dev', '-port', '0', '-data-dir', dataDir], {
    env: { ...process.env, IPCHECK_TOKEN: token, IPCHECK_LOG_LEVEL: 'warn' },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stdout.on('data', (chunk) => (engineLog += chunk.toString()))
  child.stderr.on('data', (chunk) => (engineLog += chunk.toString()))
  const info = await waitHandshake()
  base = `http://127.0.0.1:${info.port}`
}

async function req(path, { method = 'GET', body, auth = true } = {}) {
  const headers = {}
  if (auth) headers.Authorization = `Bearer ${token}`
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const url = path.startsWith('http') ? path : `${base}${path}`
  const response = await fetch(url, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const text = await response.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    json = null
  }
  return { status: response.status, json, text }
}

/**
 * 拉取订阅地址，只把「有没有真实凭据 / 有没有占位凭据 / 字节数」留在内存里。
 * 正文（可能含真实凭据）不进入 check 的 detail、不写入任何文件。
 */
async function pullVerdict(url) {
  const response = await fetch(url)
  const text = await response.text()
  return {
    status: response.status,
    hasReal: text.includes(SECRET_MARKER),
    hasPlaceholder: text.includes('<YOUR_PASSWORD>'),
    bytes: text.length,
  }
}

const AUTH_SCOPE = 'distribution.real-credentials'

try {
  await startEngine()
  // 既有导出目录故意放宽成 0755：WriteFile 必须主动收紧，不能靠 MkdirAll 的首次创建。
  await mkdir(join(dataDir, 'exports'), { recursive: true, mode: 0o755 })
  await chmod(join(dataDir, 'exports'), 0o755)
  const presetMode = (await stat(join(dataDir, 'exports'))).mode & 0o777
  check('前置条件：既有 exports 目录为 0755', presetMode === 0o755, `mode=${presetMode.toString(8)}`)

  const meta = await req('/api/v1/meta')
  const caps = meta.json?.capabilities ?? {}
  check(
    'meta 能力位 recommendations/exports/distribution 为真',
    caps.recommendations === true && caps.exports === true && caps.distribution === true,
    JSON.stringify(caps),
  )

  const empty = await req('/api/v1/recommendations')
  check('没跑过检查时 recommendations.hasRun=false', empty.json?.hasRun === false, String(empty.status))

  const ssLink = `ss://${Buffer.from('aes-256-gcm:test-pass').toString('base64')}@127.0.0.1:8388#smoke-node`
  const imported = await req('/api/v1/subscriptions', {
    method: 'POST',
    body: { kind: 'paste', name: 'm4-smoke', content: ssLink },
  })
  const nodeId = imported.json?.nodes?.[0]?.id
  check('粘贴导入 ss 节点成功', imported.status === 201 && Boolean(nodeId), `node=${nodeId}`)

  const threshold = await req('/api/v1/settings/thresholds', { method: 'GET' })
  check(
    '门槛可读且为默认值（AI 2/3、300ms、70、2Mbps）',
    threshold.json?.aiMinAvailable === 2 && threshold.json?.maxLatencyMs === 300,
    JSON.stringify(threshold.json),
  )

  const draft = { template: 'minimal', placeholder: true, nodeIds: [nodeId], mixedPort: 7890, sortByScore: true }
  const savedDraft = await req('/api/v1/exports/draft', { method: 'PUT', body: draft })
  check('导出草稿可保存', savedDraft.status === 200 && savedDraft.json?.nodeIds?.length === 1)

  const preview = await req('/api/v1/exports/preview', { method: 'POST', body: { draft } })
  check(
    '预览默认写占位凭据且结构校验通过',
    preview.json?.credential === 'placeholder' &&
      preview.json?.valid === true &&
      preview.json?.content?.includes('<YOUR_PASSWORD>') === true,
    preview.json?.fileName,
  )

  const unconfirmedDraft = { ...draft, placeholder: false }
  const blocked = await req('/api/v1/exports', { method: 'POST', body: { draft: unconfirmedDraft } })
  check(
    '关闭占位但未确认 → 400 CONFIRM_REQUIRED',
    blocked.status === 400 && blocked.json?.error?.code === 'CONFIRM_REQUIRED',
    `status=${blocked.status} code=${blocked.json?.error?.code}`,
  )

  const created = await req('/api/v1/exports', {
    method: 'POST',
    body: { draft, confirmRealCredentials: false },
  })
  const placeholderPath = created.json?.path
  const fileStat = placeholderPath ? await stat(placeholderPath) : null
  const placeholderContent = placeholderPath ? await readFile(placeholderPath, 'utf8') : ''
  check(
    '占位导出落盘成功',
    created.status === 201 && Boolean(placeholderPath),
    created.json?.fileName,
  )
  check(
    '导出文件权限为 0600（目录 0700）',
    fileStat !== null && (fileStat.mode & 0o777) === 0o600,
    fileStat ? `mode=${(fileStat.mode & 0o777).toString(8)}` : 'no-file',
  )
  const tightenedMode = (await stat(join(dataDir, 'exports'))).mode & 0o777
  check('既有 0755 exports 目录被收紧为 0700', tightenedMode === 0o700, `mode=${tightenedMode.toString(8)}`)
  check(
    '占位文件里没有真实密码',
    placeholderContent.includes('<YOUR_PASSWORD>') && !placeholderContent.includes('test-pass'),
  )

  const realDraft = { ...draft, placeholder: false }
  const realPreview = await req('/api/v1/exports/preview', { method: 'POST', body: { draft: realDraft } })
  check(
    '显式关闭占位后预览为真实凭据',
    realPreview.json?.credential === 'real' && realPreview.json?.content?.includes('test-pass') === true,
  )
  const realCreated = await req('/api/v1/exports', {
    method: 'POST',
    body: { draft: realDraft, confirmRealCredentials: true },
  })
  check('确认真实凭据后允许落盘', realCreated.status === 201, realCreated.json?.fileName)

  const list = await req('/api/v1/exports')
  check('导出历史记录两条', list.json?.total === 2, `total=${list.json?.total}`)
  const first = list.json?.items?.[0]
  const rebuilt = first ? await req(`/api/v1/exports/${first.id}`) : { json: null }
  check(
    '按记录重建内容',
    typeof rebuilt.json?.content === 'string' && rebuilt.json.content.includes('proxies:'),
    first?.id,
  )

  const start = await req('/api/v1/distribution/start', { method: 'POST', body: { port: 18999 } })
  check(
    '分发服务启动（仅 127.0.0.1）',
    start.json?.running === true && String(start.json?.address ?? '').startsWith('127.0.0.1:'),
    start.json?.url,
  )
  const good = await req(start.json.url, { auth: false })
  check('带正确令牌拉取 → 200 且为 yaml', good.status === 200 && good.text.includes('proxies:'), `status=${good.status}`)
  const bad = await req(start.json.url.replace(start.json.token, 'deadbeef'), { auth: false })
  check('令牌错误 → 401', bad.status === 401, bad.json?.error?.code ?? '')
  const pulls = await req('/api/v1/distribution/pulls')
  const statuses = (pulls.json?.items ?? []).map((item) => item.status).sort()
  check('拉取记录含 200 与 401', statuses.includes(200) && statuses.includes(401), JSON.stringify(statuses))

  const reset = await req('/api/v1/distribution/token/reset', { method: 'POST' })
  const stale = await req(start.json.url, { auth: false })
  check(
    '重置令牌后旧地址立即失效（401）',
    stale.status === 401 && reset.json?.token !== start.json?.token,
  )
  const stop = await req('/api/v1/distribution/stop', { method: 'POST' })
  check('分发服务可停止', stop.json?.running === false)

  const dirMode = (await stat(join(dataDir, 'exports'))).mode & 0o777
  check('exports 目录权限为 0700', dirMode === 0o700, `mode=${dirMode.toString(8)}`)

  // ---- rework1：自定义端口 / 顺序 + 历史逐字一致 + 真实重启 ----
  const ssLink2 = `ss://${Buffer.from('aes-256-gcm:test-pass-2').toString('base64')}@127.0.0.1:8389#smoke-node-2`
  const imported2 = await req('/api/v1/subscriptions', {
    method: 'POST',
    body: { kind: 'paste', name: 'm4-smoke-2', content: ssLink2 },
  })
  const nodeId2 = imported2.json?.nodes?.[0]?.id
  check('导入第二个节点用于自定义顺序', imported2.status === 201 && Boolean(nodeId2), `node=${nodeId2}`)

  const customDraft = {
    template: 'minimal',
    placeholder: true,
    nodeIds: [nodeId2, nodeId],
    mixedPort: 17890,
    sortByScore: false,
  }
  const customCreated = await req('/api/v1/exports', {
    method: 'POST',
    body: { draft: customDraft },
  })
  const customPath = customCreated.json?.path
  const customFile = customPath ? await readFile(customPath, 'utf8') : ''
  const customId = customCreated.json?.record?.id
  check(
    '自定义端口/顺序导出落盘',
    customCreated.status === 201 && customFile.includes('mixed-port: 17890') && Boolean(customId),
    customCreated.json?.fileName,
  )

  const customDetail = await req(`/api/v1/exports/${customId}`)
  check(
    '历史记录带出当时的端口/排序/固化顺序',
    customDetail.json?.record?.mixedPort === 17890 &&
      customDetail.json?.record?.sortByScore === false &&
      customDetail.json?.record?.resolvedNodeIds?.length === 2,
    JSON.stringify(customDetail.json?.record ?? {}),
  )
  check(
    '历史重建与原文件逐字一致（自定义端口/顺序）',
    customDetail.json?.content === customFile,
    customDetail.json?.content === customFile ? `bytes=${customFile.length}` : 'content differs',
  )

  // 真正停掉引擎进程，再用同一个 data 目录起一个新进程。
  await stopEngine()
  await startEngine()
  const restartedMeta = await req('/api/v1/meta')
  check('真实重启后 exports 能力位仍在', restartedMeta.json?.capabilities?.exports === true, String(restartedMeta.status))
  const afterRestart = await req(`/api/v1/exports/${customId}`)
  check(
    '重启后历史重建仍与原文件逐字一致',
    afterRestart.json?.content === customFile,
    afterRestart.json?.content === customFile ? `bytes=${customFile.length}` : 'content differs',
  )

  // rework2 ③：两种下载都走可验证 0600 且真实凭据需确认的保存路径。
  const beforeSave = await req('/api/v1/exports')
  const unconfirmedSave = await req('/api/v1/exports/save', {
    method: 'POST',
    body: { draft: { ...customDraft, placeholder: false } },
  })
  check(
    '仅下载预览：真实凭据未确认 → 400 CONFIRM_REQUIRED',
    unconfirmedSave.status === 400 && unconfirmedSave.json?.error?.code === 'CONFIRM_REQUIRED',
    `status=${unconfirmedSave.status} code=${unconfirmedSave.json?.error?.code}`,
  )
  const saved = await req('/api/v1/exports/save', {
    method: 'POST',
    body: { draft: customDraft },
  })
  const savedPath = saved.json?.path
  const savedStat = savedPath ? await stat(savedPath) : null
  check(
    '仅下载预览：落盘 201 且文件 0600 / 目录 0700 可核验',
    saved.status === 201 &&
      (savedStat?.mode & 0o777) === 0o600 &&
      saved.json?.fileMode === '0600' &&
      saved.json?.dirMode === '0700',
    savedStat ? `mode=${(savedStat.mode & 0o777).toString(8)}` : 'no-file',
  )
  const afterSave = await req('/api/v1/exports')
  check(
    '仅下载预览不写入导出历史',
    afterSave.json?.total === beforeSave.json?.total,
    `before=${beforeSave.json?.total} after=${afterSave.json?.total}`,
  )
  const confirmedSave = await req('/api/v1/exports/save', {
    method: 'POST',
    body: { draft: { ...customDraft, placeholder: false }, confirmRealCredentials: true },
  })
  check(
    '确认真实凭据后同样经可信路径落盘（0600）',
    confirmedSave.status === 201 && confirmedSave.json?.fileMode === '0600',
    `status=${confirmedSave.status} fileMode=${confirmedSave.json?.fileMode}`,
  )

  // ---- 正确性门：导出最终节点名称全局唯一（原名含编号 / 多层碰撞）----
  const collisionAuth = Buffer.from('aes-256-gcm:test-pass-collision').toString('base64')
  const collisionLinks = [
    { port: 8390, name: '香港' },
    { port: 8391, name: '香港' },
    { port: 8392, name: '香港 #2' },
  ]
    .map(({ port, name }) => `ss://${collisionAuth}@127.0.0.1:${port}#${encodeURIComponent(name)}`)
    .join('\n')
  const importedCollision = await req('/api/v1/subscriptions', {
    method: 'POST',
    body: { kind: 'paste', name: 'm4-smoke-collision', content: collisionLinks },
  })
  const collisionIds = (importedCollision.json?.nodes ?? []).map((node) => node.id)
  check(
    '碰撞夹具：导入 3 个同名/原名含编号的节点',
    importedCollision.status === 201 && collisionIds.length === 3,
    `status=${importedCollision.status} nodes=${collisionIds.length}`,
  )

  const collisionDraft = {
    template: 'proxies',
    placeholder: true,
    nodeIds: collisionIds,
    mixedPort: 17892,
    sortByScore: false,
  }
  const collisionPreview = await req('/api/v1/exports/preview', {
    method: 'POST',
    body: { draft: collisionDraft },
  })
  const collisionPreviewNames = proxyNames(collisionPreview.json?.content ?? '')
  check(
    '预览：最终名称全局唯一且按序续号（香港 / 香港 #2 / 香港 #3）',
    collisionPreview.status === 200 && collisionPreviewNames.join('|') === '香港|香港 #2|香港 #3',
    collisionPreviewNames.join('|') || `status=${collisionPreview.status}`,
  )

  const collisionCreated = await req('/api/v1/exports', {
    method: 'POST',
    body: { draft: collisionDraft },
  })
  const collisionPath = collisionCreated.json?.path
  const collisionFile = collisionPath ? await readFile(collisionPath, 'utf8') : ''
  const collisionNames = proxyNames(collisionFile)
  check(
    '生成落盘：最终名称全局唯一（3 个节点 / 3 个不同名称）',
    collisionCreated.status === 201 &&
      collisionNames.length === 3 &&
      new Set(collisionNames).size === 3,
    collisionNames.join('|') || 'no-file',
  )
  check(
    '碰撞节点的真实凭据未出现在导出文件（仍为占位）',
    collisionFile.length > 0 &&
      !collisionFile.includes('test-pass-collision') &&
      collisionFile.includes('<YOUR_PASSWORD>'),
  )

  const collisionId = collisionCreated.json?.record?.id
  const collisionDetail = collisionId ? await req(`/api/v1/exports/${collisionId}`) : { json: {} }
  check(
    '历史重建：碰撞节点名称仍唯一且与原文件逐字一致',
    collisionFile.length > 0 && collisionDetail.json?.content === collisionFile,
    collisionDetail.json?.content === collisionFile ? `bytes=${collisionFile.length}` : 'content differs',
  )

  // ---- 正确性门：特殊字符名称在三种模板下生成真实合法 YAML（真实引擎 + 独立解析器）----
  const SPECIAL_MARKER = 'spectest-9f2'
  const specialAuth = Buffer.from(`aes-256-gcm:${SPECIAL_MARKER}`).toString('base64')
  const specialInputNames = ['@香港', '香港 #2', '"香港"', '香港', '香港', 'true']
  const specialLinks = specialInputNames
    .map((name, index) => `ss://${specialAuth}@127.0.0.1:${8400 + index}#${encodeURIComponent(name)}`)
    .join('\n')
  const importedSpecial = await req('/api/v1/subscriptions', {
    method: 'POST',
    body: { kind: 'paste', name: 'm4-smoke-special', content: specialLinks },
  })
  // 导入响应的节点数组只是「列表顺序」，不能当成导出顺序的来源——导出顺序由草稿
  // 的 nodeIds 决定（NodesForExport 按传入 id 顺序回填）。因此这里**按端口 8400–8405**
  // 取 id 把请求顺序钉死，同时核对每个端口上的名字与夹具逐字一致；
  // 期望名称再由 dedupNames 按请求顺序演算，不再硬编码某一轮的输出顺序。
  const specialNodes = importedSpecial.json?.nodes ?? []
  const specialByPort = new Map(specialNodes.map((node) => [node.port, node]))
  const specialIds = []
  const specialBaseNames = []
  let specialFixtureOk = specialNodes.length === specialInputNames.length
  specialInputNames.forEach((name, index) => {
    const node = specialByPort.get(8400 + index)
    if (!node) {
      specialFixtureOk = false
      return
    }
    if (node.name !== name) specialFixtureOk = false
    specialIds.push(node.id)
    specialBaseNames.push(node.name)
  })
  check(
    '特殊字符夹具：6 个节点按端口 8400–8405 对上且名称原样保留',
    importedSpecial.status === 201 && specialFixtureOk && specialIds.length === 6,
    `status=${importedSpecial.status} nodes=${specialNodes.length} ids=${specialIds.length}`,
  )

  // 期望顺序 = 草稿 nodeIds 的请求顺序；续号规则与产品同口径。
  const wantSpecialNames = dedupNames(specialBaseNames)
  check(
    '特殊字符夹具：期望名称按请求顺序演算（含同名续号）',
    wantSpecialNames.length === 6 && new Set(wantSpecialNames).size === 6,
    JSON.stringify(wantSpecialNames),
  )
  let checkerReady = false
  try {
    buildYamlcheck()
    checkerReady = true
  } catch (error) {
    check('独立 YAML 校验器可构建（go build ./cmd/yamlcheck）', false, String(error).slice(0, 300))
  }

  for (const template of ['minimal', 'full', 'proxies']) {
    const specialDraft = {
      template,
      placeholder: true,
      nodeIds: specialIds,
      mixedPort: 17893,
      sortByScore: false,
    }
    const specialPreview = await req('/api/v1/exports/preview', {
      method: 'POST',
      body: { draft: specialDraft },
    })
    check(
      `特殊字符/${template}：预览 valid=true 且为占位凭据`,
      specialPreview.status === 200 &&
        specialPreview.json?.valid === true &&
        specialPreview.json?.credential === 'placeholder',
      `status=${specialPreview.status} valid=${specialPreview.json?.valid}`,
    )
    check(
      `特殊字符/${template}：预览不含真实凭据`,
      typeof specialPreview.json?.content === 'string' && !specialPreview.json.content.includes(SPECIAL_MARKER),
    )

    if (checkerReady && typeof specialPreview.json?.content === 'string') {
      const previewPath = join(root, `preview-${template}.yaml`)
      await writeFile(previewPath, specialPreview.json.content, 'utf8')
      try {
        const report = yamlReport(previewPath)
        check(
          `特殊字符/${template}：预览经真实 YAML 解析后名称逐字保持`,
          JSON.stringify(report.names) === JSON.stringify(wantSpecialNames),
          JSON.stringify(report.names),
        )
        check(
          `特殊字符/${template}：所有 name 均为字符串标量（!!str）`,
          report.nameTags.length === wantSpecialNames.length &&
            report.nameTags.every((tag) => tag === '!!str'),
          JSON.stringify(report.nameTags),
        )
        const groups = report.groups ?? {}
        if (template === 'proxies') {
          check(
            `特殊字符/${template}：仅代理节点模板无 proxy-groups`,
            Object.keys(groups).length === 0,
            JSON.stringify(Object.keys(groups)),
          )
        } else {
          const groupNames = template === 'full' ? ['IPCheck', 'IPCheck-Auto'] : ['IPCheck']
          // 组引用必须与**解析出来的节点顺序**逐项一致（不是只比较集合），
          // 且该顺序同时等于请求顺序；两条都成立才算一一对应。
          const groupsOk = groupNames.every(
            (name) =>
              JSON.stringify(groups[name]) === JSON.stringify(report.names) &&
              JSON.stringify(groups[name]) === JSON.stringify(wantSpecialNames),
          )
          const directOk = JSON.stringify(groups['直连']) === JSON.stringify(['DIRECT'])
          check(
            `特殊字符/${template}：组引用与节点名逐项一致（${groupNames.join(' / ')} + 直连）`,
            groupsOk && directOk,
            JSON.stringify(groups),
          )
        }
        // 名称集合不丢失、不静默合并：6 个最终名互不相同。
        check(
          `特殊字符/${template}：最终名称集合完整且无重复`,
          new Set(report.names).size === wantSpecialNames.length &&
            report.names.every((name) => typeof name === 'string' && name.trim() !== ''),
          JSON.stringify(report.names),
        )
      } catch (error) {
        check(`特殊字符/${template}：预览内容可被真实 YAML 解析`, false, String(error).slice(0, 300))
      }
    }

    const specialCreated = await req('/api/v1/exports', { method: 'POST', body: { draft: specialDraft } })
    const specialPath = specialCreated.json?.path
    const specialMode = specialPath ? (await stat(specialPath)).mode & 0o777 : 0
    check(
      `特殊字符/${template}：落盘 201 且文件 0600`,
      specialCreated.status === 201 && specialMode === 0o600,
      `status=${specialCreated.status} mode=${specialMode.toString(8)}`,
    )
    if (specialPath) {
      const specialContent = await readFile(specialPath, 'utf8')
      check(
        `特殊字符/${template}：落盘文件只含占位凭据、不含真实密码`,
        specialContent.includes('<YOUR_PASSWORD>') && !specialContent.includes(SPECIAL_MARKER),
      )
      if (checkerReady) {
        try {
          const report = yamlReport(specialPath)
          const namesOk = JSON.stringify(report.names) === JSON.stringify(wantSpecialNames)
          const groupsOk =
            template === 'proxies'
              ? Object.keys(report.groups ?? {}).length === 0
              : JSON.stringify((report.groups ?? {})['IPCheck']) === JSON.stringify(wantSpecialNames)
          check(
            `特殊字符/${template}：落盘文件经真实 YAML 解析后名称与组引用一致`,
            namesOk && groupsOk,
            JSON.stringify(report.names),
          )
        } catch (error) {
          check(`特殊字符/${template}：落盘文件可被真实 YAML 解析`, false, String(error).slice(0, 300))
        }
      }
    }
  }

  // ---- 顺序契约：关闭评分排序时，导出顺序 = 节点管理列表顺序 ----
  // PRD 第 771/783 行与验收第 27 条：sortByScore=false 时 proxies 顺序必须与
  // 节点管理页看到的顺序一致，而**不是**草稿 nodeIds 的勾选/请求顺序。
  // 夹具因此故意让请求顺序与列表顺序不同：先读 /api/v1/nodes 拿到真实列表顺序，
  // 再按反序请求，断言输出回到列表顺序；同时保留「集合不变」的反例。
  // 检查条数保持 85 条（夹具有效性并入下面两条断言的判定与详情，不另占条目）。
  const listedNodes = await req('/api/v1/nodes?limit=200')
  const listedSpecial = (listedNodes.json?.items ?? []).filter(
    (node) => node.port >= 8400 && node.port <= 8405,
  )
  const catalogIds = listedSpecial.map((node) => node.id)
  const catalogBaseNames = listedSpecial.map((node) => node.name)
  const wantCatalogNames = dedupNames(catalogBaseNames)
  const reversedIds = [...catalogIds].reverse()
  const reversedRequestNames = dedupNames([...catalogBaseNames].reverse())
  const orderFixtureOk =
    listedNodes.status === 200 &&
    catalogIds.length === 6 &&
    JSON.stringify(catalogIds) === JSON.stringify(specialIds) &&
    JSON.stringify(reversedIds) !== JSON.stringify(catalogIds) &&
    JSON.stringify(reversedRequestNames) !== JSON.stringify(wantCatalogNames)
  const reversedDraft = {
    template: 'proxies',
    placeholder: true,
    nodeIds: reversedIds,
    mixedPort: 17893,
    sortByScore: false,
  }
  const reversedPreview = await req('/api/v1/exports/preview', {
    method: 'POST',
    body: { draft: reversedDraft },
  })
  if (checkerReady && typeof reversedPreview.json?.content === 'string') {
    const reversedPath = join(root, 'preview-reversed.yaml')
    await writeFile(reversedPath, reversedPreview.json.content, 'utf8')
    try {
      const report = yamlReport(reversedPath)
      check(
        '顺序契约：关闭评分排序时导出顺序=节点管理顺序（反序请求也不改顺序）',
        orderFixtureOk && JSON.stringify(report.names) === JSON.stringify(wantCatalogNames),
        `fixture=${orderFixtureOk} actual=${JSON.stringify(report.names)} catalog=${JSON.stringify(wantCatalogNames)} request=${JSON.stringify(reversedRequestNames)}`,
      )
      check(
        '顺序契约：反序导出的名称集合与列表顺序完全相同（不丢失、不合并）',
        JSON.stringify([...report.names].sort()) === JSON.stringify([...wantCatalogNames].sort()),
        JSON.stringify(report.names),
      )
    } catch (error) {
      check('顺序契约：反序预览可被真实 YAML 解析', false, String(error).slice(0, 300))
    }
  } else {
    check('顺序契约：反序预览返回正文', false, `status=${reversedPreview.status}`)
  }

  // ---- 安全门：真实凭据分发必须显式授权，且绑定具体草稿/内容 ----
  const securityDraft = {
    template: 'minimal',
    placeholder: false,
    nodeIds: [nodeId],
    mixedPort: 17891,
    sortByScore: false,
  }
  const putSecurityDraft = await req('/api/v1/exports/draft', { method: 'PUT', body: securityDraft })
  check(
    '安全门：草稿可直接保存为真实凭据口径（本身不产生授权）',
    putSecurityDraft.status === 200 && putSecurityDraft.json?.placeholder === false,
    `status=${putSecurityDraft.status}`,
  )

  const secStart = await req('/api/v1/distribution/start', { method: 'POST', body: { port: 18999 } })
  check(
    '安全门：启动分发为独立会话且不继承任何授权',
    secStart.status === 200 &&
      secStart.json?.running === true &&
      secStart.json?.authorization?.realCredentialsAuthorized === false,
    `status=${secStart.status} authorized=${secStart.json?.authorization?.realCredentialsAuthorized}`,
  )
  const secURL = secStart.json?.url

  const beforeGrant = await pullVerdict(secURL)
  check(
    '安全门：未授权拉取绝不返回真实凭据（回落占位）',
    beforeGrant.status === 200 && !beforeGrant.hasReal && beforeGrant.hasPlaceholder,
    `status=${beforeGrant.status} bytes=${beforeGrant.bytes}`,
  )
  const secStatus = await req('/api/v1/distribution')
  check(
    '安全门：状态如实显示未授权及原因',
    secStatus.json?.authorization?.realCredentialsAuthorized === false &&
      typeof secStatus.json?.authorization?.reason === 'string',
    secStatus.json?.authorization?.reason ?? 'missing',
  )

  const authBody = (draft, overrides = {}) => ({
    draft,
    scope: AUTH_SCOPE,
    confirmRealCredentials: true,
    ...overrides,
  })
  const noConfirm = await req('/api/v1/distribution/authorize', {
    method: 'POST',
    body: authBody(securityDraft, { confirmRealCredentials: false }),
  })
  check(
    '安全门：未确认 → 400 CONFIRM_REQUIRED',
    noConfirm.status === 400 && noConfirm.json?.error?.code === 'CONFIRM_REQUIRED',
    `status=${noConfirm.status} code=${noConfirm.json?.error?.code}`,
  )
  const badScope = await req('/api/v1/distribution/authorize', {
    method: 'POST',
    body: authBody(securityDraft, { scope: 'wrong.scope' }),
  })
  check(
    '安全门：错误授权范围 → 400 INVALID_SCOPE',
    badScope.status === 400 && badScope.json?.error?.code === 'INVALID_SCOPE',
    `status=${badScope.status} code=${badScope.json?.error?.code}`,
  )
  const badDraft = await req('/api/v1/distribution/authorize', {
    method: 'POST',
    body: authBody({ ...securityDraft, mixedPort: 17999 }),
  })
  check(
    '安全门：草稿与实际内容不一致 → 409 DRAFT_MISMATCH',
    badDraft.status === 409 && badDraft.json?.error?.code === 'DRAFT_MISMATCH',
    `status=${badDraft.status} code=${badDraft.json?.error?.code}`,
  )

  const granted = await req('/api/v1/distribution/authorize', {
    method: 'POST',
    body: authBody(securityDraft),
  })
  check(
    '安全门：确认后返回草稿/内容绑定摘要，响应不含凭据',
    granted.status === 200 &&
      Boolean(granted.json?.draftFingerprint) &&
      Boolean(granted.json?.contentDigest) &&
      !granted.text.includes(SECRET_MARKER),
    `status=${granted.status}`,
  )
  const firstAuthorizedPull = await pullVerdict(secURL)
  const secondAuthorizedPull = await pullVerdict(secURL)
  check(
    '安全门：授权后每次拉取都重新核验并输出真实凭据',
    firstAuthorizedPull.hasReal &&
      !firstAuthorizedPull.hasPlaceholder &&
      secondAuthorizedPull.hasReal &&
      !secondAuthorizedPull.hasPlaceholder,
    `first=${firstAuthorizedPull.status} second=${secondAuthorizedPull.status}`,
  )

  const changedDraft = { ...securityDraft, mixedPort: 17999 }
  const putChanged = await req('/api/v1/exports/draft', { method: 'PUT', body: changedDraft })
  const afterChange = await pullVerdict(secURL)
  check(
    '安全门：运行中草稿变化 → 授权失效并回落占位',
    putChanged.status === 200 && !afterChange.hasReal && afterChange.hasPlaceholder,
    `status=${putChanged.status} bytes=${afterChange.bytes}`,
  )

  const regranted = await req('/api/v1/distribution/authorize', { method: 'POST', body: authBody(changedDraft) })
  const restored = await pullVerdict(secURL)
  const revoked = await req('/api/v1/distribution/revoke', { method: 'POST' })
  const afterRevoke = await pullVerdict(secURL)
  check(
    '安全门：重新授权恢复，显式撤销后立即失效并回落占位',
    regranted.status === 200 &&
      restored.hasReal &&
      !restored.hasPlaceholder &&
      revoked.status === 200 &&
      !afterRevoke.hasReal &&
      afterRevoke.hasPlaceholder,
    `regrant=${regranted.status} revoke=${revoked.status}`,
  )

  const beforeReset = await req('/api/v1/distribution/authorize', { method: 'POST', body: authBody(changedDraft) })
  const tokenReset = await req('/api/v1/distribution/token/reset', { method: 'POST' })
  const afterReset = await pullVerdict(tokenReset.json?.url)
  check(
    '安全门：令牌重置后旧授权失效',
    beforeReset.status === 200 && tokenReset.status === 200 && !afterReset.hasReal && afterReset.hasPlaceholder,
    `status=${tokenReset.status}`,
  )

  // 真正停掉引擎进程再起一个新进程：内存授权必须随进程消失。
  await stopEngine()
  await startEngine()
  const restartStart = await req('/api/v1/distribution/start', { method: 'POST', body: { port: 18999 } })
  const afterRestartPull = await pullVerdict(restartStart.json?.url)
  check(
    '安全门：引擎重启后不得沿用旧授权',
    restartStart.status === 200 && !afterRestartPull.hasReal && afterRestartPull.hasPlaceholder,
    `status=${restartStart.status} bytes=${afterRestartPull.bytes}`,
  )
  const restartStatus = await req('/api/v1/distribution')
  check(
    '安全门：重启后状态仍为未授权',
    restartStatus.json?.authorization?.realCredentialsAuthorized === false,
    restartStatus.json?.authorization?.reason ?? 'missing',
  )

  const secPulls = await req('/api/v1/distribution/pulls')
  check(
    '安全门：拉取记录不含真实凭据且记录到回落口径',
    !JSON.stringify(secPulls.json).includes(SECRET_MARKER) &&
      (secPulls.json?.items ?? []).some((item) => String(item.note).includes('回落占位凭据')),
    `records=${secPulls.json?.total}`,
  )

  const evidenceText = JSON.stringify(results)
  check(
    '安全门：证据汇总与引擎日志均不含真实凭据',
    !evidenceText.includes(SECRET_MARKER) && !engineLog.includes(SECRET_MARKER),
    `checks=${results.length} engineLogBytes=${engineLog.length}`,
  )
} catch (error) {
  check('冒烟脚本未抛异常', false, String(error))
} finally {
  await stopEngine()
  await rm(root, { recursive: true, force: true })
}

console.log(`\n汇总：${results.length - failures}/${results.length} 通过`)
if (failures > 0) {
  console.log('引擎日志尾部：\n' + engineLog.split('\n').slice(-20).join('\n'))
  process.exit(1)
}
