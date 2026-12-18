#!/usr/bin/env node
/**
 * macOS UI 验收（先在主检出运行 pnpm build）。
 * node scripts/evidence/capture-native-window-matrix.mjs [--phase=all|matrix|modal] [--packaged-qa]
 * 使用默认沙盒、生产 app:// 渲染和独立回环夹具。证据写入 build/native-window-matrix/。
 */
// inPage 的回调由 Electron 渲染进程执行。
/* global document, getComputedStyle, innerWidth, innerHeight, devicePixelRatio, location, requestAnimationFrame */
import { spawn, execFileSync } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { stopChild, waitForProcessExit } from '../lib/process-management.mjs'

const ROOT = path.resolve(import.meta.dirname, '../..')
const { values } = parseArgs({ options: {
  phase: { type: 'string', default: 'all' },
  'packaged-qa': { type: 'boolean' },
  help: { type: 'boolean' },
} })
if (values.help) {
  console.log('用法：node scripts/evidence/capture-native-window-matrix.mjs [--phase=all|matrix|modal] [--packaged-qa]')
  process.exit(0)
}
const phase = values.phase
if (!['all', 'matrix', 'modal'].includes(phase)) throw new Error('使用 --phase=all、--phase=matrix 或 --phase=modal')
if (process.platform !== 'darwin') throw new Error('原生窗口矩阵需要 macOS')

const packaged = values['packaged-qa'] === true
const desktop = path.join(ROOT, 'desktop')
const qaRoot = process.env.IPCHECK_QA_ROOT ? path.resolve(process.env.IPCHECK_QA_ROOT) : ROOT
const bundleContents = path.join(qaRoot, 'build/qa/IPCheck-qa-darwin-arm64.app/Contents')
const resources = path.join(bundleContents, 'Resources')
const APP = packaged ? path.join(resources, 'app') : desktop
const ELECTRON = packaged ? path.join(bundleContents, 'MacOS/IPCheck')
  : path.join(desktop, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')
const FIXTURE = path.join(import.meta.dirname, 'fixtures/native-window-matrix-engine.py')
const FIXTURE_INPUTS = [FIXTURE, ...['ui-review-engine.py', 'a7-fake-engine.py']
  .map((name) => path.join(path.dirname(FIXTURE), name))]
const FRONTEND = packaged ? path.join(resources, 'frontend') : path.join(ROOT, 'frontend/dist')
const TIMEOUT = 5_000
const WINDOWS = [[1280, 800], [1024, 680]]
const THEMES = [['light', '浅色'], ['dark', '深色']]
const BUTTONS = 'button, [role="button"]'
const DIALOGS = '[role="dialog"], [role="alertdialog"]'
const NAV = 'nav[aria-label="主导航"] a'
const SCENARIO_TIMEOUT = 1_500
const PAGES = [
  ['overview', '概览', '/overview', '@刷新数据'],
  ['nodes', '节点管理', '/nodes', '@导入订阅'],
  ['runs', '检查任务', '/runs', '@开始检查'],
  ['trends', '趋势分析', '/trends', '[aria-label="时间范围"] button[aria-checked="true"]'],
  ['recommend', '节点推荐', '/recommend', '@调整门槛'],
  ['export', '配置导出', '/export', '@生成并下载'],
  ['settings', '设置', '/settings/subscriptions', '@导入订阅'],
]
const KEYS = { Tab: 9, Enter: 13, Escape: 27 }

function hash(data) {
  return createHash('sha256').update(data).digest('hex')
}

async function buildIdentity() {
  const assets = (await readdir(FRONTEND, { recursive: true, withFileTypes: true }))
    .filter((entry) => entry.isFile())
    .map((entry) => path.join(entry.parentPath, entry.name))
  const files = [...assets, path.join(APP, 'dist/main/index.cjs'), path.join(APP, 'dist/preload/index.cjs')].sort()
  if (!assets.includes(path.join(FRONTEND, 'index.html'))) throw new Error('缺少前端构建入口，请先运行 pnpm build')
  files.push(...FIXTURE_INPUTS)
  if (packaged) files.push(ELECTRON, path.join(bundleContents, 'Info.plist'), path.join(resources, 'qa-manifest.json'))
  files.sort()
  const chunks = await Promise.all(files.map(async (file) => [path.relative(ROOT, file), hash(await readFile(file))]))
  return { files: chunks.length, sha256: hash(JSON.stringify(chunks)) }
}

async function until(read, accept, label, timeoutMs = TIMEOUT) {
  const deadline = Date.now() + timeoutMs
  do {
    runSignal.throwIfAborted()
    const value = await read()
    if (accept(value)) return value
    await delay(70, undefined, { signal: runSignal })
  } while (Date.now() < deadline)
  throw new Error(label)
}

function loopbackUrl(raw, protocol) {
  const url = new URL(raw)
  if (url.protocol !== protocol || url.hostname !== '127.0.0.1' || !url.port || url.username || url.password) {
    throw new Error('取证只允许连接本轮启动的回环端点')
  }
  return url
}

function openCdp(url, onEvent = () => {}) {
  const ws = new WebSocket(loopbackUrl(url, 'ws:'))
  const pending = new Map()
  let sequence = 0
  const opened = new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('CDP 连接超时')), TIMEOUT)
    ws.addEventListener('open', () => { clearTimeout(timer); resolve() }, { once: true })
    ws.addEventListener('error', () => { clearTimeout(timer); reject(new Error('CDP 连接失败')) }, { once: true })
  })
  ws.addEventListener('message', ({ data }) => {
    const { id, result, error, method, params } = JSON.parse(data)
    if (id === undefined) {
      if (method) onEvent(method, params)
      return
    }
    const request = pending.get(id)
    if (!request) return
    pending.delete(id)
    clearTimeout(request.timer)
    if (error) request.reject(new Error(`${request.method}：CDP ${error.code}`))
    else request.resolve(result)
  })
  ws.addEventListener('close', () => {
    for (const request of pending.values()) {
      clearTimeout(request.timer)
      request.reject(new Error(`${request.method}：CDP 已断开`))
    }
    pending.clear()
  })

  return {
    opened,
    close: () => ws.close(),
    async send(method, params = {}) {
      await opened
      if (ws.readyState !== WebSocket.OPEN) throw new Error(`${method}：CDP 已断开`)
      return new Promise((resolve, reject) => {
        const id = ++sequence
        const timer = setTimeout(() => {
          pending.delete(id)
          reject(new Error(`${method}：CDP 请求超时`))
        }, TIMEOUT)
        pending.set(id, { resolve, reject, timer, method })
        ws.send(JSON.stringify({ id, method, params }))
      })
    },
  }
}

async function evaluate(client, expression, main = false) {
  const response = await client.send('Runtime.evaluate', {
    expression, returnByValue: true, awaitPromise: true, includeCommandLineAPI: main,
  })
  if (response.exceptionDetails) throw new Error(`${main ? '主进程' : '渲染进程'}取证表达式失败`)
  return response.result?.value
}

function inPage(client, fn, ...args) {
  return evaluate(client, `(${fn.toString()})(${args.map((arg) => JSON.stringify(arg)).join(',')})`)
}

// 只读取 DOM 来定位目标。实际点击与键盘输入通过 CDP Input 送入测试窗口。
function control(client, selector, label = null, scope = 'body') {
  return inPage(client, (parent, query, text) => {
    const node = [...(document.querySelector(parent)?.querySelectorAll(query) ?? [])].find((element) => {
      const visible = element.getClientRects().length > 0 && getComputedStyle(element).visibility === 'visible'
      const caption = element.textContent.trim().replace(/\s+/g, ' ')
      return visible && (text === null || caption.replace(/（\d+）$/, '') === text)
    })
    if (!node) return null
    const { left, top, right, bottom, width, height } = node.getBoundingClientRect()
    const x = left + width / 2
    const y = top + height / 2
    const inside = left >= -1 && top >= -1 && right <= innerWidth + 1 && bottom <= innerHeight + 1
    const enabled = !node.matches(':disabled, [aria-disabled="true"]') && !node.closest('[inert]')
    const hit = inside && node.contains(document.elementFromPoint(x, y))
    return { x, y, inside, enabled, hit, active: node === document.activeElement, top }
  }, scope, selector, label)
}

async function click(client, selector, label = null, scope = 'body') {
  const point = await until(() => control(client, selector, label, scope),
    (value) => value?.hit && value.enabled, `无法操作「${label ?? selector}」`)
  const params = { x: point.x, y: point.y, button: 'left', clickCount: 1 }
  await client.send('Input.dispatchMouseEvent', { type: 'mousePressed', ...params })
  await client.send('Input.dispatchMouseEvent', { type: 'mouseReleased', ...params })
}

async function clickDialogControl(client, selector, label = null, clickCount = 1) {
  const rect = await inPage(client, (root, query, text) => {
    const node = [...(document.querySelector(root)?.querySelectorAll(query) ?? [])].find((element) => {
      const caption = (element.getAttribute('aria-label') || element.textContent).trim().replace(/\s+/g, ' ')
      return element.getClientRects().length > 0 && (text === null || caption === text)
    })
    if (!node) return null
    node.scrollIntoView({ block: 'center', inline: 'nearest' })
    const bounds = node.getBoundingClientRect()
    return { x: bounds.left + bounds.width / 2, y: bounds.top + bounds.height / 2,
      visible: bounds.left >= 0 && bounds.top >= 0 && bounds.right <= innerWidth && bounds.bottom <= innerHeight }
  }, DIALOGS, selector, label)
  if (!rect?.visible) throw new Error(`对话框操作「${label ?? selector}」不可见`)
  const params = { x: rect.x, y: rect.y, button: 'left', clickCount }
  await client.send('Input.dispatchMouseEvent', { type: 'mousePressed', ...params })
  await client.send('Input.dispatchMouseEvent', { type: 'mouseReleased', ...params })
}

async function enterBlankName(client) {
  const selector = 'input[aria-label="订阅名称"]'
  await clickDialogControl(client, selector, null, 3)
  const selected = await inPage(client, (query) => {
    const field = document.activeElement
    return field?.matches(query) && field.selectionStart === 0 && field.selectionEnd === field.value.length
  }, selector)
  if (!selected) throw new Error('真实鼠标没有选中完整订阅名称')
  // 通过浏览器文本输入替换选区，以空白值触发产品的必填校验。
  await client.send('Input.insertText', { text: ' ' })
  await until(() => inPage(client, (root, input) => (
    document.querySelector(`:is(${root}) ${input}`)?.value === ' '
  ), DIALOGS, selector), Boolean, '浏览器未输入空白订阅名称')
}

async function key(client, name, modifiers = 0) {
  const params = {
    key: name, code: name, windowsVirtualKeyCode: KEYS[name], modifiers,
  }
  await client.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', ...params })
  if (name === 'Enter' || name === ' ') {
    await client.send('Input.dispatchKeyEvent', {
      type: 'char', ...params, text: name === 'Enter' ? '\r' : ' ', unmodifiedText: name === 'Enter' ? '\r' : ' ',
    })
  }
  await client.send('Input.dispatchKeyEvent', { type: 'keyUp', ...params })
}

function windowState(client, size = null) {
  return evaluate(client, `(() => {
    const { BrowserWindow, app, screen } = require('electron')
    const win = BrowserWindow.getAllWindows().find((item) => item.webContents.getURL().startsWith('app://ipcheck/'))
    if (!win) return null
    const size = ${JSON.stringify(size)}
    if (size) win.setBounds({ width: size[0], height: size[1] })
    const prefs = win.webContents.getLastWebPreferences()
    return {
      bounds: win.getBounds(), content: win.getContentBounds(), minimum: win.getMinimumSize(),
      visible: win.isVisible(), scale: screen.getDisplayMatching(win.getBounds()).scaleFactor,
      appVersion: app.getVersion(), electronVersion: process.versions.electron,
      packaged: app.isPackaged,
      sandbox: prefs.sandbox === true && !app.commandLine.hasSwitch('no-sandbox'),
      contextIsolation: prefs.contextIsolation === true, nodeIntegration: prefs.nodeIntegration === true,
      webSecurity: prefs.webSecurity === true
    }
  })()`, true)
}

function viewport(client) {
  return inPage(client, () => ({ width: innerWidth, height: innerHeight, scale: devicePixelRatio }))
}

async function resize(main, page, [width, height]) {
  await windowState(main, [width, height])
  const state = await until(() => windowState(main),
    (value) => value?.bounds.width === width && value.bounds.height === height, `原生窗口未达到 ${width}×${height}`)
  const renderer = await until(() => viewport(page), (value) => (
    Math.abs(value.width - state.content.width) <= 1 && Math.abs(value.height - state.content.height) <= 1
  ), '渲染视口与原生内容区未同步')
  if (!state.visible || state.minimum.join('x') !== '1024x680') throw new Error('原生窗口可见性或最小尺寸与产品契约不符')
  return { ...state, renderer }
}

async function theme(page, [expected, label]) {
  await click(page, '[aria-label="外观"] [role="radio"]', label)
  return until(() => inPage(page, () => ({
    theme: document.documentElement.dataset.theme,
    selected: document.querySelector('[aria-label="外观"] [aria-checked="true"]')?.textContent.trim(),
  })), (value) => value.theme === expected && value.selected === label, `外观未切换到${label}`)
}

async function navigate(page, [, label, route]) {
  await click(page, NAV, label)
  return until(() => inPage(page, () => ({
    origin: `${location.protocol}//${location.host}`,
    route: location.pathname,
    heading: document.querySelector('main h1')?.textContent.trim(),
    active: document.querySelector('nav[aria-label="主导航"] a[aria-current="page"]')?.textContent.trim(),
    links: document.querySelectorAll('nav[aria-label="主导航"] a').length,
  })), (value) => value.origin === 'app://ipcheck' && value.route === route
    && value.heading === label && value.active === label && value.links === PAGES.length, `导航未达到「${label}」`)
}

function overflow(page) {
  return inPage(page, () => [
    ['document', document.scrollingElement], ['shell', document.querySelector('.app-shell')],
    ['main', document.querySelector('main')], ['page', document.querySelector('.app-page')],
  ].map(([name, element]) => ({
    name, client: element?.clientWidth ?? 0, scroll: element?.scrollWidth ?? 0,
  })))
}

async function wheel(page, dy) {
  const size = await viewport(page)
  await page.send('Input.dispatchMouseEvent', {
    type: 'mouseWheel', x: Math.floor(size.width * 0.75), y: Math.floor(size.height * 0.6), deltaX: 0, deltaY: dy,
  })
  await delay(100, undefined, { signal: runSignal })
}

async function visibleAction(page, [id, , , action]) {
  if (id === 'runs') await click(page, BUTTONS, '全选', 'main')
  const selector = action.startsWith('@') ? BUTTONS : action
  const label = action.startsWith('@') ? action.slice(1) : null
  let target = await control(page, selector, label, 'main')
  let scrolls = 0
  for (; target && !target.hit && scrolls < 8; scrolls += 1) {
    await wheel(page, target.top < 0 ? -400 : 400)
    target = await control(page, selector, label, 'main')
  }
  return { action, hit: Boolean(target?.hit), enabled: Boolean(target?.enabled), scrolls }
}

async function screenshot(page, out, name) {
  await inPage(page, () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))))
  const { data } = await page.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false })
  const png = Buffer.from(data, 'base64')
  if (png.length < 100 || png.subarray(0, 8).toString('hex') !== '89504e470d0a1a0a') throw new Error('截图无效')
  await writeFile(path.join(out, name), png, { flag: 'wx' })
  return { file: name, sha256: hash(png), width: png.readUInt32BE(16), height: png.readUInt32BE(20) }
}

async function matrix(main, page, out, report) {
  const captured = new Set()
  for (const size of WINDOWS) {
    const native = await resize(main, page, size)
    for (const appearance of THEMES) {
      await theme(page, appearance)
      for (const item of PAGES) {
        const result = { size: size.join('x'), theme: appearance[0], page: item[0], passed: false }
        report.matrix.push(result)
        try {
          result.navigation = await navigate(page, item)
          await wheel(page, -5_000)
          result.native = { bounds: native.bounds, content: native.content, minimum: native.minimum, renderer: native.renderer }
          result.layout = await overflow(page)
          result.screenshot = await screenshot(page, out, `${result.size}-${result.theme}-${result.page}.png`)
          const unique = !captured.has(result.screenshot.sha256)
          captured.add(result.screenshot.sha256)
          result.primary = await visibleAction(page, item)
          result.failures = []
          if (result.layout.some((box) => box.client < 1 || box.scroll > box.client + 1)) result.failures.push('页面横向溢出')
          if (!unique) result.failures.push('截图重复')
          if (!result.primary.hit || !result.primary.enabled) result.failures.push('主要操作不可见或不可用')
          result.passed = result.failures.length === 0
        } catch (error) {
          result.failures = [error.message]
        }
      }
      console.log(`[window] ${size.join('×')} ${appearance[1]}已采集`)
    }
  }
}

function dialogFocus(page) {
  return inPage(page, (selector) => {
    const dialog = [...document.querySelectorAll(selector)].findLast((node) => node.getClientRects().length > 0 && !node.closest('[inert]'))
    const current = document.activeElement
    if (!dialog) return null
    return {
      inside: dialog.contains(current), ordinal: [...dialog.querySelectorAll('*')].indexOf(current),
      control: current.getAttribute('aria-label') || current.getAttribute('role') || current.tagName.toLowerCase(),
      hiddenControl: Boolean(current.closest('.sr-only, [hidden], [inert], [aria-hidden="true"]')),
      fileButton: current.matches('button') && current.textContent.trim() === '选择文件',
      modal: dialog.getAttribute('aria-modal') === 'true',
    }
  }, DIALOGS)
}

async function traverseDialog(page, modifiers) {
  const visited = new Set()
  let reachedFileButton = false
  for (let index = 0; index < 36; index += 1) {
    await key(page, 'Tab', modifiers)
    const focus = await dialogFocus(page)
    if (!focus?.inside) return { passed: false, visited: visited.size, escaped: focus?.control ?? '无对话框' }
    if (focus.hiddenControl) return { passed: false, visited: visited.size, hiddenControl: focus.control }
    if (visited.has(focus.ordinal)) return { passed: visited.size > 1, visited: visited.size, reachedFileButton }
    if (focus.fileButton) reachedFileButton = true
    visited.add(focus.ordinal)
  }
  return { passed: false, visited: visited.size, escaped: '未在限定次数内循环' }
}

async function axEvidence(page, title, expectedError) {
  const { nodes } = await page.send('Accessibility.getFullAXTree')
  const dialog = nodes.find((node) => !node.ignored && ['dialog', 'alertdialog'].includes(node.role?.value)
    && node.name?.value.trim() === title)
  const byId = new Map(nodes.map((node) => [node.nodeId, node]))
  function containsText(node) {
    return Boolean(node && (node.name?.value.includes(expectedError) || node.childIds?.some((id) => containsText(byId.get(id)))))
  }
  const queue = dialog ? [dialog] : []
  let announced = false
  for (const node of queue) {
    if (!node.ignored && (node.role?.value === 'alert' || node.properties?.some((prop) => (
      prop.name === 'live' && ['polite', 'assertive'].includes(prop.value.value)
    ))) && containsText(node)) announced = true
    queue.push(...(node.childIds ?? []).map((id) => byId.get(id)).filter(Boolean))
  }
  return { dialog: Boolean(dialog), announced,
    backgroundHidden: !nodes.some((node) => !node.ignored && node.role?.value === 'navigation' && node.name?.value === '主导航') }
}

function visibleDialogError(page, expectedError) {
  return inPage(page, (selector, text) => {
    const dialog = [...document.querySelectorAll(selector)].findLast((node) => !node.closest('[inert]'))
    const alert = dialog?.querySelector('[role="alert"]')
    const body = alert?.closest('.app-dialog__body')
    if (!body || !alert.textContent.includes(text)) return false
    const box = body.getBoundingClientRect()
    const rect = alert.getBoundingClientRect()
    const hit = document.elementFromPoint(rect.left + rect.width / 2, rect.top + rect.height / 2)
    return rect.top >= box.top - 1 && rect.bottom <= box.bottom + 1 && alert.contains(hit)
  }, DIALOGS, expectedError)
}

async function openWithKeyboard(page, label) {
  await until(() => control(page, BUTTONS, label, 'main'), (value) => value?.enabled, `找不到订阅操作「${label}」`)
  for (let tab = 0; tab < 48; tab += 1) {
    if ((await control(page, BUTTONS, label, 'main'))?.active) {
      await key(page, 'Enter')
      return
    }
    await key(page, 'Tab')
  }
  throw new Error(`键盘未能到达「${label}」`)
}

function editTrigger(page, itemName, scrollIntoView = false) {
  return inPage(page, (name, shouldScroll) => {
    const table = document.querySelector('[role="table"][aria-label="订阅列表"]')
    const row = [...(table?.querySelectorAll('[role="row"]') ?? [])]
      .find((element) => element.querySelector('[role="cell"] .app-cell-strong')?.textContent.trim() === name)
    const button = [...(row?.querySelectorAll('button') ?? [])]
      .find((element) => element.textContent.trim() === '编辑')
    if (!button) return null
    if (shouldScroll) button.scrollIntoView({ block: 'center', inline: 'nearest' })
    const rect = button.getBoundingClientRect()
    const x = rect.left + rect.width / 2
    const y = rect.top + rect.height / 2
    return { x, y, visible: !button.disabled && button.contains(document.elementFromPoint(x, y)),
      active: button === document.activeElement }
  }, itemName, scrollIntoView)
}

async function openModalTrigger(page, scenario) {
  if (scenario.id === 'edit') {
    const trigger = await until(() => editTrigger(page, scenario.itemName, true),
      (point) => point?.visible, '找不到合成订阅行内的可操作编辑按钮')
    const mouse = { x: trigger.x, y: trigger.y, button: 'left', clickCount: 1 }
    await page.send('Input.dispatchMouseEvent', { type: 'mousePressed', ...mouse })
    await page.send('Input.dispatchMouseEvent', { type: 'mouseReleased', ...mouse })
    return
  }
  await openWithKeyboard(page, scenario.trigger)
}

async function modal(main, page, out, report, writeRequests) {
  await resize(main, page, WINDOWS[1])
  await theme(page, THEMES[1])
  for (const scenario of [
    { id: 'import', title: '导入订阅', trigger: '导入订阅', submit: '开始导入', error: '请填写订阅名称' },
    { id: 'edit', title: '编辑订阅', itemName: '键盘校验订阅', submit: '保存', error: '订阅名称不能为空' },
  ]) {
    const result = { scenario: scenario.id, passed: false }
    report.modal.push(result)
    try {
      await navigate(page, PAGES.find(([id]) => id === 'settings'))
      await openModalTrigger(page, scenario)
      await until(() => dialogFocus(page), Boolean, '订阅对话框没有打开')
      result.initial = await dialogFocus(page)
      result.forward = await traverseDialog(page, 0)
      if (scenario.id === 'import') await clickDialogControl(page, 'input[aria-label="订阅地址"]')
      else await clickDialogControl(page, 'input[aria-label="订阅名称"]')
      result.backward = await traverseDialog(page, 8)
      if (scenario.id === 'import') {
        await clickDialogControl(page, BUTTONS, '本地文件')
        await until(() => control(page, BUTTONS, '选择文件', DIALOGS), (button) => button?.enabled, '未进入本地文件导入模式')
        result.fileMode = {
          forward: await traverseDialog(page, 0),
          backward: await traverseDialog(page, 8),
        }
        await clickDialogControl(page, BUTTONS, '订阅链接')
        await until(() => control(page, 'input[aria-label="订阅地址"]', null, DIALOGS), Boolean, '未返回订阅链接模式')
      }
      const before = writeRequests.size
      if (scenario.id === 'edit') {
        await enterBlankName(page)
      }
      await click(page, BUTTONS, scenario.submit, DIALOGS)
      const visible = await until(() => visibleDialogError(page, scenario.error), Boolean,
        '订阅校验错误未完整显示在弹窗滚动区内', SCENARIO_TIMEOUT)
      result.validation = { text: scenario.error, visible, noWrite: writeRequests.size === before,
        ...(await axEvidence(page, scenario.title, scenario.error)) }
      result.settingsStyles = await inPage(page, () => {
        const root = document.querySelector('.app-dialog')
        const body = root?.querySelector('.app-dialog__body')
        const input = root?.querySelector('.app-input')
        const form = root?.querySelector('.app-form-grid')
        return {
          settingsScope: root?.classList.contains('app-page--t15-text') === true,
          bodyPadding: body ? getComputedStyle(body).padding : null,
          inputHeight: input ? getComputedStyle(input).height : null,
          formColumns: form ? getComputedStyle(form).gridTemplateColumns : null,
        }
      })
      result.screenshot = await screenshot(page, out, `modal-${scenario.id}-validation.png`)
      await key(page, 'Escape')
      try {
        await until(() => dialogFocus(page), (focus) => !focus, 'Esc 未关闭对话框', 900)
        result.escaped = true
        const trigger = scenario.id === 'edit'
          ? () => editTrigger(page, scenario.itemName)
          : () => control(page, BUTTONS, scenario.trigger, 'main')
        result.restored = await until(trigger, (value) => value?.active, '焦点未返回原操作', 900)
          .then(() => true, () => false)
        result.focusAfterClose = await inPage(page, () => {
          const active = document.activeElement
          return {
            tag: active?.tagName.toLowerCase() ?? null,
            id: active?.id || null,
            label: active?.getAttribute('aria-label') ?? null,
            backgroundInert: Boolean(document.getElementById('main-content')?.closest('[inert]')),
          }
        })
      } catch {
        result.escaped = false
        result.restored = false
      }
      result.passed = result.initial.inside && result.initial.modal && result.forward.passed && result.backward.passed
        && (scenario.id !== 'import' || Object.values(result.fileMode).every((cycle) => cycle.passed && cycle.reachedFileButton))
        && result.validation.dialog && result.validation.announced && result.validation.backgroundHidden
        && result.validation.noWrite && result.escaped && result.restored
        && result.settingsStyles.settingsScope && result.settingsStyles.bodyPadding === '12px 16px'
        && result.settingsStyles.inputHeight === '32px'
    } catch (error) {
      result.failure = error.message
    } finally {
      if (await dialogFocus(page)) {
        await click(page, BUTTONS, '取消', DIALOGS)
        await until(() => dialogFocus(page), (focus) => !focus, '取消后对话框仍然打开')
      }
    }
  }
}

const controller = new AbortController()
const runSignal = controller.signal
const runTimeLimit = setTimeout(() => controller.abort(new Error('本轮超过 3 分钟')), 180_000)
const stopOnSignal = () => controller.abort(new Error('本轮被中断'))
process.once('SIGINT', stopOnSignal)
process.once('SIGTERM', stopOnSignal)

let out
let runtime
let appProcess
let fixtureProcess
let mainEndpoint
let main
let page
const report = { phase, platform: process.platform, arch: process.arch, startedAt: new Date().toISOString(), matrix: [], modal: [],
  appMode: packaged ? 'arm64-qa-bundle' : 'workspace-build',
  voiceOver: 'Chromium AX 验证可访问名称、模态隔离和播报语义。实际读屏播报、转子和朗读顺序需 VoiceOver 实机验证。' }

try {
  report.checkout = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: ROOT, encoding: 'utf8' }).trim()
  report.build = await buildIdentity()
  const parent = path.join(ROOT, 'build/native-window-matrix')
  await mkdir(parent, { recursive: true })
  out = await mkdtemp(path.join(parent, 'run-'))
  runtime = await mkdtemp(path.join(os.tmpdir(), 'ipcheck-window-matrix-'))
  const fixtureData = path.join(runtime, 'fixture')
  const userData = path.join(runtime, 'profile')
  await mkdir(userData)
  const env = Object.fromEntries(Object.entries(process.env).filter(([name]) => (
    !/^(IPCHECK_|ELECTRON_|VITE_|NODE_OPTIONS$|NODE_PATH$|PYTHON|(?:ALL|HTTPS?|NO)_PROXY$)/i.test(name)
  )))
  fixtureProcess = spawn('/usr/bin/python3', ['-I', '-S', '-B', FIXTURE, '--data-dir', fixtureData], {
    cwd: runtime, env: { ...env, IPCHECK_FAKE_PORT: '0' }, detached: true, stdio: 'ignore',
  })
  fixtureProcess.on('error', () => controller.abort(new Error('无法启动回环夹具')))
  const fixture = await until(async () => {
    try { return JSON.parse(await readFile(path.join(fixtureData, 'engine.json'), 'utf8')) } catch (error) {
      if (error.code === 'ENOENT' || error instanceof SyntaxError) return null
      throw error
    }
  }, (value) => value?.pid === fixtureProcess.pid && value.baseUrl, '回环夹具没有完成握手')
  const fixtureUrl = loopbackUrl(fixture.baseUrl, 'http:').origin
  report.fixture = path.relative(ROOT, FIXTURE)

  appProcess = spawn(ELECTRON, [...(packaged ? [] : [APP]), `--user-data-dir=${userData}`,
    '--remote-debugging-address=127.0.0.1', '--remote-debugging-port=0', '--inspect=127.0.0.1:0',
    '--disable-background-networking', '--no-proxy-server', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',
  ], {
    cwd: runtime, detached: true, stdio: ['ignore', 'ignore', 'pipe'],
    env: { ...env, IPCHECK_USER_DATA: userData, IPCHECK_ENGINE_EXTERNAL: '1', IPCHECK_ENGINE_URL: fixtureUrl,
      IPCHECK_TOKEN: randomUUID() },
  })
  appProcess.on('error', () => controller.abort(new Error('无法启动项目 Electron。请先安装已有依赖并执行 pnpm build')))
  let diagnostics = ''
  const endpoints = {}
  appProcess.stderr.setEncoding('utf8')
  appProcess.stderr.on('data', (text) => {
    diagnostics = (diagnostics + text).slice(-4_096)
    endpoints.main ??= diagnostics.match(/Debugger listening on (ws:\/\/127\.0\.0\.1:\d+\/\S+)/)?.[1]
    endpoints.browser ??= diagnostics.match(/DevTools listening on (ws:\/\/127\.0\.0\.1:\d+\/\S+)/)?.[1]
  })
  await until(() => {
    if (appProcess.exitCode !== null) throw new Error(`Electron 在启动时退出（${appProcess.exitCode}）`)
    return endpoints
  }, (value) => value.main && value.browser, 'Electron 未发布本次运行的回环调试端点', 18_000)
  mainEndpoint = endpoints.main
  main = openCdp(mainEndpoint)
  const browser = loopbackUrl(endpoints.browser, 'ws:')
  const target = await until(async () => {
    const response = await fetch(`http://${browser.host}/json/list`, { signal: AbortSignal.timeout(1_000), redirect: 'error' })
    const targets = await response.json()
    return targets.find((item) => item.type === 'page' && item.url?.startsWith('app://ipcheck/'))
  }, (value) => value?.webSocketDebuggerUrl, '未发现应用的 app://ipcheck 页面', 20_000)
  if (loopbackUrl(target.webSocketDebuggerUrl, 'ws:').host !== browser.host) throw new Error('渲染目标与本轮调试端点不一致')
  const writeRequests = new Set()
  let blockedRequests = 0
  page = openCdp(target.webSocketDebuggerUrl, (method, params) => {
    if (method === 'Network.requestWillBeSent' && ['POST', 'PATCH'].includes(params.request.method)
      && params.request.url.startsWith(`${fixtureUrl}/api/v1/subscriptions`)) writeRequests.add(params.requestId)
    if (method === 'Fetch.requestPaused') {
      const allowed = new URL(params.request.url).origin === fixtureUrl
      if (!allowed) blockedRequests += 1
      void page?.send(allowed ? 'Fetch.continueRequest' : 'Fetch.failRequest', {
        requestId: params.requestId, ...(allowed ? {} : { errorReason: 'BlockedByClient' }),
      }).catch(() => {})
    }
  })
  await page.send('Fetch.enable', { patterns: [{ urlPattern: 'http://*' }, { urlPattern: 'https://*' }] })
  await page.send('Network.enable')
  await page.send('Page.bringToFront')
  await until(() => inPage(page, () => Boolean(document.querySelector(
    '.app-engine-card[data-status="ready"], [data-testid="first-run-guide"][data-engine-status="ready"]',
  ))), Boolean, '前端未连上本轮合成引擎', 18_000)
  report.window = await windowState(main)
  if (report.window?.packaged !== packaged) throw new Error('Electron 实际运行模式与取证目标不一致')
  if (!report.window?.sandbox || !report.window.contextIsolation || report.window.nodeIntegration || !report.window.webSecurity) {
    throw new Error('本轮未使用产品默认的 Electron 沙盒和渲染防护')
  }
  if (await inPage(page, () => Boolean(document.querySelector('[data-testid="first-run-guide"]')))) {
    await click(page, BUTTONS, '暂缓，稍后再说', '[data-testid="first-run-guide"]')
    await until(() => inPage(page, () => !document.querySelector('[data-testid="first-run-guide"]')), Boolean, '首检暂缓没有生效')
  }
  await until(() => inPage(page, () => Boolean(document.querySelector('.app-engine-card[data-status="ready"]') && document.querySelector('.app-nav'))), Boolean, '引擎就绪后窗口所需内容未挂载', 18000)
  if (phase !== 'modal') {
    await matrix(main, page, out, report)
  }
  if (phase !== 'matrix') {
    await page.send('Accessibility.enable')
    await modal(main, page, out, report, writeRequests)
  }
  report.blockedNonFixtureRequests = blockedRequests
  if (blockedRequests) throw new Error('应用发出了非夹具 HTTP 请求，本轮已拦截，请检查场景')
  if ((await buildIdentity()).sha256 !== report.build.sha256) throw new Error('构建产物在取证期间发生变化，请用同一份产物重新验证')
} catch (error) {
  report.failure = error.message
} finally {
  clearTimeout(runTimeLimit)
  process.removeListener('SIGINT', stopOnSignal)
  process.removeListener('SIGTERM', stopOnSignal)
  if (appProcess?.pid) {
    if (main && appProcess.exitCode === null && appProcess.signalCode === null) {
      try {
        report.quitRequested = await evaluate(main, `(() => {
          const { app } = require('electron')
          setImmediate(() => app.quit())
          return true
        })()`, true)
      } catch (error) {
        report.quitRequestError = error.message
      }
    }
    // Node inspector 会等待调试连接断开后结束进程。正常退出检测必须先释放 CDP。
    main?.close()
    main = undefined
    page?.close()
    page = undefined
    const exited = await waitForProcessExit(appProcess, 3_500)
    report.normalQuit = exited && appProcess.exitCode === 0 && appProcess.signalCode === null
    // 退出等待超时后仅清理本轮自启动的进程，保留独立的退出结果。
    if (!exited && mainEndpoint) {
      report.cleanupUsedAppExit = true
      main = openCdp(mainEndpoint)
      try {
        await evaluate(main, `(() => {
          const { app } = require('electron')
          setImmediate(() => app.exit(0))
          return true
        })()`, true)
      } catch (error) {
        report.cleanupRequestError = error.message
      } finally {
        main.close()
        main = undefined
      }
      await waitForProcessExit(appProcess, 1_000)
    }
    if (appProcess.exitCode === null && appProcess.signalCode === null) stopChild(appProcess, 'SIGKILL')
    report.electronExited = await waitForProcessExit(appProcess, 2_000)
    report.electronExitCode = appProcess.exitCode
    report.electronExitSignal = appProcess.signalCode
    if (!report.electronExited) report.failure ??= 'Electron 没有退出'
  }
  main?.close()
  page?.close()
  if (fixtureProcess?.pid) {
    stopChild(fixtureProcess)
    if (!(await waitForProcessExit(fixtureProcess, 1_500))) stopChild(fixtureProcess, 'SIGKILL')
    report.fixtureStopped = await waitForProcessExit(fixtureProcess, 1_500)
    if (!report.fixtureStopped) report.failure ??= '回环夹具未退出'
  }
  if (runtime && (report.electronExited ?? true) && (report.fixtureStopped ?? true)) {
    await rm(runtime, { recursive: true, force: true })
  }
  const expectedPages = phase === 'modal' ? 0 : 28
  const expectedModals = phase === 'matrix' ? 0 : 2
  report.passed = !report.failure && report.normalQuit === true && report.fixtureStopped === true
    && report.matrix.length === expectedPages && report.modal.length === expectedModals
    && [...report.matrix, ...report.modal].every((entry) => entry.passed)
  report.finishedAt = new Date().toISOString()
  if (out) {
    await writeFile(path.join(out, 'results.json'), `${JSON.stringify(report, null, 2)}\n`, { flag: 'wx' })
    console.log(`[window] 证据：${path.join(out, 'results.json')}`)
  }
  for (const row of [...report.matrix, ...report.modal].filter((entry) => !entry.passed)) {
    console.error(`[window] 未通过 ${[row.size, row.theme, row.page, row.scenario].filter(Boolean).join(' ')}：${row.failures?.join('；') ?? row.failure ?? '可访问性断言失败，详见 JSON'}`)
  }
  if (report.failure) console.error(`[window] ${report.failure}`)
  if (report.normalQuit === false) console.error('[window] Electron 未正常退出，清理详情见 JSON')
  console.log(`[window] ${report.passed ? 'PASS' : 'FAIL'}，窗口矩阵 ${report.matrix.filter((row) => row.passed).length}/${expectedPages}，订阅弹窗 ${report.modal.filter((row) => row.passed).length}/${expectedModals}`)
  process.exitCode = report.passed ? 0 : 1
}
