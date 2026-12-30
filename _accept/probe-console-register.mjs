// probe-console-register.mjs —— 用户端「注册 → 自动登录」真实浏览器路径验证
// 校验点：
//   1. 登录卡片可切到注册态（确认密码框出现、按钮文案变化）
//   2. 前端预校验拦得住（用户名过短 / 密码过短 / 两次不一致）
//   3. 真实提交注册 → 自动登录 → 页面 reload → 登录遮罩消失、token 落盘、渲染出控制台正文
//   4. 已注册用户名再次注册 → 服务端 409 提示原样展示（不是「注册失败：undefined」）
import { spawn } from 'node:child_process'
import { existsSync } from 'node:fs'

const EDGE = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe', 'C:/Program Files/Microsoft/Edge/Application/msedge.exe'].find((p) => existsSync(p))
const BASE = 'http://127.0.0.1:18088'
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))
const PORT = 9500 + Math.floor(Math.random() * 150)
const CHILD = spawn(EDGE, ['--headless=new', '--disable-gpu', '--hide-scrollbars', '--no-first-run', '--no-default-browser-check',
  '--remote-debugging-port=' + PORT, '--user-data-dir=C:/Windows/Temp/edge-creg-' + PORT, '--window-size=1440,950', 'about:blank'], { stdio: 'ignore' })

let msgId = 0
const pending = new Map()
let ws
function send(method, params = {}) {
  const id = (msgId += 1); ws.send(JSON.stringify({ id, method, params }))
  return new Promise((res, rej) => { pending.set(id, { resolve: res, reject: rej }); setTimeout(() => { if (pending.has(id)) { pending.delete(id); rej(new Error('timeout ' + method)) } }, 40000) })
}

const pass = []
const fail = []
const check = (n, ok, d = '') => { ok ? pass.push(n) : fail.push(n + (d ? ' | ' + d : '')); console.log((ok ? '  PASS ' : '  FAIL ') + n + (ok ? '' : ' ' + d)) }

async function main() {
  let targets
  for (let i = 0; i < 60; i += 1) { try { const r = await fetch('http://127.0.0.1:' + PORT + '/json/list'); targets = await r.json(); if (targets?.length) break } catch {} await sleep(300) }
  const page = targets.find((t) => t.type === 'page') || targets[0]
  ws = new WebSocket(page.webSocketDebuggerUrl)
  await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej })
  const errs = []
  ws.onmessage = (e) => {
    const m = JSON.parse(e.data)
    if (m.id && pending.has(m.id)) { const p = pending.get(m.id); pending.delete(m.id); m.error ? p.reject(new Error(m.error.message)) : p.resolve(m.result); return }
    if (m.method === 'Runtime.exceptionThrown') errs.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text)
  }
  await send('Page.enable'); await send('Runtime.enable'); await send('Network.enable')
  const ev = async (x) => {
    const r = await send('Runtime.evaluate', { expression: x, returnByValue: true, awaitPromise: true })
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text)
    return r.result?.value
  }

  await send('Page.navigate', { url: BASE + '/console/?fresh=' + Date.now() })
  await sleep(2200)
  await ev(`localStorage.clear(); 'ok'`)
  await send('Page.navigate', { url: BASE + '/console/?fresh2=' + Date.now() })
  await sleep(2200)

  console.log('== 1. 登录态基线 ==')
  check('登录遮罩可见', await ev(`getComputedStyle(document.getElementById('loginMask')).display !== 'none'`))
  check('默认按钮=登录', (await ev(`document.getElementById('loginBtn').textContent.trim()`)) === '登录')

  console.log('== 2. 切换到注册态 ==')
  await ev(`document.getElementById('authSwitch').click(); 'ok'`)
  await sleep(400)
  check('确认密码框出现', await ev(`document.getElementById('regConfirmWrap').style.display === 'block'`))
  check('按钮=注册并登录', (await ev(`document.getElementById('loginBtn').textContent.trim()`)) === '注册并登录')
  check('副标题切换', (await ev(`document.getElementById('loginSub').textContent`)).includes('创建新账号'))

  console.log('== 3. 前端预校验 ==')
  await ev(`(()=>{document.getElementById('loginUser').value='ab';document.getElementById('loginPass').value='123456';document.getElementById('loginPass2').value='123456';document.getElementById('loginBtn').click();return 1})()`)
  await sleep(300)
  check('用户名过短被拦', (await ev(`document.getElementById('loginErr').textContent`)).includes('至少 3'))
  await ev(`(()=>{document.getElementById('loginUser').value='okname';document.getElementById('loginPass').value='123';document.getElementById('loginPass2').value='123';document.getElementById('loginBtn').click();return 1})()`)
  await sleep(300)
  check('密码过短被拦', (await ev(`document.getElementById('loginErr').textContent`)).includes('至少 6'))
  await ev(`(()=>{document.getElementById('loginPass').value='12345678';document.getElementById('loginPass2').value='87654321';document.getElementById('loginBtn').click();return 1})()`)
  await sleep(300)
  check('两次不一致被拦', (await ev(`document.getElementById('loginErr').textContent`)).includes('不一致'))

  console.log('== 4. 真实注册 → 自动登录 ==')
  const uname = 'ui' + String(Date.now()).slice(-8)
  await ev(`(()=>{document.getElementById('loginUser').value=${JSON.stringify(uname)};
    document.getElementById('loginPass').value='ui-pass-123';
    document.getElementById('loginPass2').value='ui-pass-123';
    document.getElementById('loginBtn').click();return 1})()`)
  // 注册成功会 location.reload()，等待新文档就绪
  await sleep(4200)
  const after = JSON.parse(await ev(`JSON.stringify({
    maskHidden: getComputedStyle(document.getElementById('loginMask')).display === 'none',
    hasToken: !!localStorage.getItem('prismhub_console_token') || Object.keys(localStorage).some(k=>/token/i.test(k)),
    keys: Object.keys(localStorage),
    bodyLen: document.getElementById('view').textContent.trim().length,
    stillOnLogin: !!document.getElementById('loginBtn')
  })`))
  console.log('     注册后状态:', JSON.stringify(after))
  check('注册后自动登录（遮罩消失）', after.maskHidden === true)
  check('token 已落盘', after.hasToken === true)
  check('渲染出控制台正文', after.bodyLen > 40, 'bodyLen=' + after.bodyLen)

  console.log('== 5. 重名注册提示 ==')
  await ev(`localStorage.clear(); 'ok'`)
  await send('Page.navigate', { url: BASE + '/console/?fresh3=' + Date.now() })
  await sleep(2200)
  await ev(`document.getElementById('authSwitch').click(); 'ok'`)
  await sleep(300)
  await ev(`(()=>{document.getElementById('loginUser').value=${JSON.stringify(uname)};
    document.getElementById('loginPass').value='ui-pass-123';
    document.getElementById('loginPass2').value='ui-pass-123';
    document.getElementById('loginBtn').click();return 1})()`)
  await sleep(2500)
  const err = await ev(`document.getElementById('loginErr').textContent`)
  console.log('     重名提示:', err)
  check('重名提示来自服务端且可读', /已存在|注册失败/.test(err) && !/undefined/.test(err), err)

  console.log('\n异常:', errs.length ? errs : '无')
  console.log('汇总: ' + pass.length + ' PASS / ' + fail.length + ' FAIL')
  if (fail.length) { fail.forEach((f) => console.log('  - ' + f)); process.exitCode = 1 }
}
main().then(() => { try { CHILD.kill() } catch {} process.exit(process.exitCode || 0) }).catch((e) => { console.error(String(e)); try { CHILD.kill() } catch {} process.exit(1) })
