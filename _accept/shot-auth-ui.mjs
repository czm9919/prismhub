// shot-auth-ui.mjs —— 认证相关 UI 的真实渲染验收（截图 + DOM 断言，零依赖，用本机 Edge）
// 覆盖：
//   运营后台 /admin/#/accounts：实时数据（不是演示数据）、当前登录账号不可禁用、新建账号弹窗字段齐备
//   用户端 /console/：登录态与注册态双态切换、确认密码框、前端预校验
// 用法：node _accept/shot-auth-ui.mjs [--out shots-auth] [--base http://127.0.0.1:18088]
//
// 坑（踩过，别再踩）：
//   1. 登录态必须通过 PHAPI.login 写入 —— 它同时写 token / role / username 三个键，
//      只塞 token 会让应用判成未登录，页面静默回落到 MOCK 演示数据，
//      于是「页面有内容」但其实是假数据，截图验收会假绿。
//   2. /admin/ 与 /admin/#/accounts 只差 hash，导航不会重新加载文档，
//      所以写入会话后必须整页跳转（带 ?r= 时间戳）或 Page.reload。
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, writeFileSync } from 'node:fs'

const EDGE = [
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Microsoft/Edge/Application/msedge.exe',
].find((p) => existsSync(p))
if (!EDGE) { console.error('未找到 Edge，无法渲染验收'); process.exit(2) }

const argv = process.argv.slice(2)
let OUT = 'shots-auth'
let BASE = 'http://127.0.0.1:18088'
for (let i = 0; i < argv.length; i += 1) {
  if (argv[i] === '--out') { OUT = argv[i + 1]; i += 1; continue }
  if (argv[i] === '--base') { BASE = argv[i + 1]; i += 1; continue }
}
if (!existsSync(OUT)) mkdirSync(OUT, { recursive: true })

const ADMIN_USER = process.env.PRISMHUB_ADMIN_USERNAME || 'admin'
const ADMIN_PASS = process.env.PRISMHUB_ADMIN_PASSWORD || 'Cxf810606'
const W = 1440, H = 950

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const PORT = 9400 + Math.floor(Math.random() * 300)
const child = spawn(EDGE, [
  '--headless=new', '--disable-gpu', '--hide-scrollbars', '--no-first-run',
  '--no-default-browser-check', '--disable-lcd-text',
  '--remote-debugging-port=' + PORT,
  '--user-data-dir=C:/Windows/Temp/edge-authui-' + PORT,
  '--window-size=' + W + ',' + H,
  'about:blank',
], { stdio: 'ignore' })

let msgId = 0
const pending = new Map()
let ws
function send(method, params = {}) {
  const id = (msgId += 1)
  ws.send(JSON.stringify({ id, method, params }))
  return new Promise((res, rej) => {
    pending.set(id, { resolve: res, reject: rej })
    setTimeout(() => { if (pending.has(id)) { pending.delete(id); rej(new Error('timeout ' + method)) } }, 45000)
  })
}

const pass = [], fail = [], events = []
const check = (n, ok, d = '') => { ok ? pass.push(n) : fail.push(n + (d ? ' | ' + d : '')); console.log((ok ? '  PASS ' : '  FAIL ') + n + (ok ? '' : ' ' + d)) }

async function main() {
  let targets
  for (let i = 0; i < 60; i += 1) {
    try { const r = await fetch('http://127.0.0.1:' + PORT + '/json/list'); targets = await r.json(); if (targets?.length) break } catch { /* 等浏览器起 */ }
    await sleep(300)
  }
  if (!targets) { console.error('浏览器未就绪'); process.exit(2) }
  const page = targets.find((t) => t.type === 'page') || targets[0]
  ws = new WebSocket(page.webSocketDebuggerUrl)
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej })
  ws.onmessage = (ev) => {
    const m = JSON.parse(ev.data)
    if (m.id && pending.has(m.id)) {
      const { resolve, reject } = pending.get(m.id); pending.delete(m.id)
      if (m.error) reject(new Error(m.error.message)); else resolve(m.result)
      return
    }
    if (m.method === 'Runtime.exceptionThrown') events.push('exception: ' + (m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text))
    if (m.method === 'Runtime.consoleAPICalled' && m.params.type === 'error') events.push('console.error: ' + (m.params.args || []).map((a) => a.value ?? a.description).join(' '))
    if (m.method === 'Network.responseReceived' && m.params.response.status >= 400) events.push('http.' + m.params.response.status + ' ' + m.params.response.url)
  }
  await send('Page.enable'); await send('Runtime.enable'); await send('Network.enable')

  const ev = async (x) => {
    const r = await send('Runtime.evaluate', { expression: x, returnByValue: true, awaitPromise: true })
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text)
    return r.result?.value
  }
  const nav = async (url, wait = 1800) => { await send('Page.navigate', { url }); await sleep(wait) }
  const shot = async (name) => {
    const r = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: true })
    writeFileSync(OUT + '/' + name + '.png', Buffer.from(r.data, 'base64'))
    console.log('  shot ' + name + '.png')
  }

  console.log('== 1. 运营后台 · 账号管理（实时数据）==')
  await nav(BASE + '/admin/')
  const lr = await ev(`(async()=>{ try { await window.PHAPI.login(${JSON.stringify(ADMIN_USER)}, ${JSON.stringify(ADMIN_PASS)}); return 'ok'; } catch(e){ return 'fail:' + (e && e.message); } })()`)
  check('管理员登录写入会话', lr === 'ok', String(lr))
  // 整页加载到账号页（hash 导航不会重载文档，会沿用登录前的演示态）
  await nav(BASE + '/admin/?r=' + Date.now() + '#/accounts', 3200)

  const pg = JSON.parse(await ev(`JSON.stringify({
    title: (document.querySelector('h1,.page-title')||{}).textContent || '',
    rowCount: document.querySelectorAll('tbody tr').length,
    demoMark: document.body.innerHTML.includes('acc-demo'),
    rows: [...document.querySelectorAll('tbody tr')].map(tr=>[...tr.children].map(td=>td.textContent.trim()).join('|')),
    sidebar: [...document.querySelectorAll('.side-item span')].map(s=>s.textContent.trim()),
    hasNewBtn: !!document.querySelector('[data-modal="account-new"]')
  })`))
  check('命中账号管理页', pg.title === '账号管理', pg.title)
  check('侧边栏含账号管理（10 项）', pg.sidebar.includes('账号管理') && pg.sidebar.length === 10, String(pg.sidebar.length))
  check('渲染真实账号行（非演示数据）', pg.rowCount > 0 && pg.demoMark === false, 'rowCount=' + pg.rowCount + ' demo=' + pg.demoMark)
  check('当前登录账号显示「当前账号」而非禁用按钮', pg.rows.some((r) => r.startsWith(ADMIN_USER + '|') && r.includes('当前账号')), pg.rows.find((r) => r.startsWith(ADMIN_USER + '|')) || '')
  check('其它账号仍可禁用', pg.rows.filter((r) => r.includes('|禁用')).length >= 1)
  check('新建账号入口存在', pg.hasNewBtn === true)
  await shot('admin-accounts')

  console.log('== 2. 运营后台 · 新建账号弹窗 ==')
  await ev(`document.querySelector('[data-modal="account-new"]').click(); 'ok'`)
  await sleep(700)
  const md = JSON.parse(await ev(`JSON.stringify({
    open: !document.getElementById('modalMask').classList.contains('hidden'),
    title: (document.getElementById('modalTitle')||{}).textContent,
    inputs: [...document.querySelectorAll('#modalBody input')].length,
    hasRoleSelect: !!document.querySelector('#modalBody select'),
    roleOptions: [...document.querySelectorAll('#modalBody select option')].map(o=>o.value),
    hint: (document.getElementById('modalBody')||{}).textContent.replace(/\\s+/g,' ').trim().slice(0, 200),
    foot: (document.getElementById('modalFoot')||{}).textContent.trim()
  })`))
  check('弹窗打开', md.open === true)
  check('标题=新建账号', md.title === '新建账号', md.title)
  check('含用户名/密码两个输入 + 角色下拉', md.inputs === 2 && md.hasRoleSelect === true, 'inputs=' + md.inputs)
  check('角色选项含 customer/admin', ['customer', 'admin'].every((x) => md.roleOptions.includes(x)), String(md.roleOptions))
  check('提示口令至少 8 位', md.hint.includes('8'), md.hint)
  await shot('admin-accounts-new')
  await ev(`document.getElementById('modalClose').click(); 'ok'`)
  await sleep(300)

  console.log('== 3. 用户端 · 登录/注册双态 ==')
  await nav(BASE + '/console/?fresh=' + Date.now(), 2200)
  await ev(`localStorage.clear(); 'ok'`)
  await nav(BASE + '/console/?fresh2=' + Date.now(), 2200)
  const lg = JSON.parse(await ev(`JSON.stringify({
    sub: document.getElementById('loginSub').textContent,
    btn: document.getElementById('loginBtn').textContent.trim(),
    sw: document.getElementById('authSwitch').textContent.trim(),
    confirm: document.getElementById('regConfirmWrap').style.display
  })`))
  check('默认登录态：按钮=登录', lg.btn === '登录', lg.btn)
  check('默认登录态：确认密码隐藏', lg.confirm === 'none', lg.confirm)
  check('默认登录态：有注册入口', lg.sw.includes('注册一个'), lg.sw)
  await shot('console-login')

  await ev(`document.getElementById('authSwitch').click(); 'ok'`)
  await sleep(400)
  const rg = JSON.parse(await ev(`JSON.stringify({
    sub: document.getElementById('loginSub').textContent,
    btn: document.getElementById('loginBtn').textContent.trim(),
    sw: document.getElementById('authSwitch').textContent.trim(),
    confirm: document.getElementById('regConfirmWrap').style.display,
    hint: document.getElementById('regHint').textContent
  })`))
  check('注册态：按钮=注册并登录', rg.btn === '注册并登录', rg.btn)
  check('注册态：确认密码可见', rg.confirm === 'block', rg.confirm)
  check('注册态：可切回登录', rg.sw.includes('返回登录'), rg.sw)
  check('注册态：口令下限提示 6 位', rg.hint.includes('6'), rg.hint)
  await shot('console-register')

  console.log('== 4. 用户端 · 前端预校验 ==')
  const trySubmit = async (u, p, p2) => {
    await ev(`(()=>{document.getElementById('loginUser').value=${JSON.stringify(u)};
      document.getElementById('loginPass').value=${JSON.stringify(p)};
      document.getElementById('loginPass2').value=${JSON.stringify(p2)};
      document.getElementById('loginBtn').click();return 1})()`)
    await sleep(350)
    return ev(`document.getElementById('loginErr').textContent`)
  }
  check('用户名过短被拦', (await trySubmit('ab', '12345678', '12345678')).includes('至少 3'))
  check('密码过短被拦', (await trySubmit('okname', '123', '123')).includes('至少 6'))
  check('两次不一致被拦', (await trySubmit('okname', '12345678', '87654321')).includes('不一致'))

  console.log('\n异常/失败请求:', events.length ? events : '无')
  writeFileSync(OUT + '/report.json', JSON.stringify({ pass, fail, events }, null, 2))
  console.log('汇总: ' + pass.length + ' PASS / ' + fail.length + ' FAIL（截图见 ' + OUT + '/）')
  if (fail.length) { fail.forEach((f) => console.log('  - ' + f)); process.exitCode = 1 }
}

main().then(() => { try { child.kill() } catch { /* ignore */ } process.exit(process.exitCode || 0) })
  .catch((e) => { console.error(String(e)); try { child.kill() } catch { /* ignore */ } process.exit(1) })
