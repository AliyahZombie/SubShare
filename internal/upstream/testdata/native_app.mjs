import {writeFileSync} from "node:fs";
// Native Electron UI acceptance. No renderer/network/model API is mocked here.
const origin = `http://127.0.0.1:${process.argv[2]}`;
const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
let socket;
try {
  let target;
  const deadline = Date.now() + 45000;
  while (Date.now() < deadline) {
    try {
      const pages = await (await fetch(origin + '/json/list')).json();
      target = pages.find(page => page.type === 'page' && page.title === 'Antigravity');
      if (target) break;
    } catch {}
    await pause(200);
  }
  if (!target) throw Error('native_window_missing');
  socket = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
  let serial = 0;
  const pending = new Map();
  socket.onmessage = event => {
    const value = JSON.parse(event.data);
    if (value.id && pending.has(value.id)) {
      pending.get(value.id)(value); pending.delete(value.id);
    }
  };
  const command = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++serial;
    const timeout = setTimeout(() => { pending.delete(id); reject(Error('native_cdp_timeout')); }, 15000);
    pending.set(id, value => { clearTimeout(timeout); value.error ? reject(Error('native_cdp_error')) : resolve(value.result); });
    socket.send(JSON.stringify({id, method, params}));
  });
  const evaluate = async expression => {
    const result = await command('Runtime.evaluate', {expression, returnByValue:true});
    if (result.exceptionDetails) throw Error('native_ui_expression_failed');
    return result.result.value;
  };
  await command('Runtime.enable');
  let ready = false;
  for (let i=0; i<100; i++) {
    await evaluate(`(() => {const button=[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='Continue');if(button)button.click()})()`);
    ready = await evaluate(`!!document.querySelector('[contenteditable="true"]')`);
    if (ready) break;
    await pause(300);
  }
  if (!ready) throw Error('native_editor_not_ready');
  const privateIdentity = await evaluate(`document.body.innerText.includes('fictional-private@example.invalid')`);
  if (privateIdentity) throw Error('native_identity_leak');
  const clickText = async label => evaluate(`Array.from(document.querySelectorAll('button,a,[role="button"]')).find(e=>e.textContent.trim()===${JSON.stringify(label)})?.click()`);
  await clickText('Settings');await pause(400);
  await evaluate(`Array.from(document.querySelectorAll('button,a,[role="button"]')).find(e=>e.textContent.includes('alias@example.invalid'))?.click()`);await pause(400);
  const consent = await evaluate(`(() => {const toggle=document.querySelector('[role="switch"]');if(!toggle)return false;if(toggle.getAttribute('aria-checked')==='false')toggle.click();return true})()`);
  if(!consent)throw Error('native_consent_toggle_missing');
  for(const type of ['keyDown','keyUp']) await command('Input.dispatchKeyEvent',{type,key:'Escape',code:'Escape',windowsVirtualKeyCode:27});await pause(400);
  await evaluate(`document.querySelector('[contenteditable="true"]').focus()`);
  await command('Input.insertText', {text:'Reply exactly fixture-native-ok without tools.'});
  for (const type of ['keyDown','keyUp']) await command('Input.dispatchKeyEvent', {type,key:'Enter',code:'Enter',windowsVirtualKeyCode:13});
  let received = false;
  for(let i=0;i<150;i++) {
    received = await evaluate(`document.body.innerText.includes('fixture-native-ok')`);
    const replied = await evaluate(`document.body.innerText.includes('fixture-app-response')`);
    if (replied) {received = true; break;}
    await pause(200);
  }
  const reply = await evaluate(`document.body.innerText.includes('fixture-app-response')`);
  if (!reply) {
    const state = await evaluate(`({editor:!!document.querySelector('[contenteditable="true"]'),error:document.body.innerText.toLowerCase().includes('error'),balance:document.body.innerText.includes('insufficient_balance'), model:document.body.innerText.includes('Gemini 2.5 Pro')})`);
    console.log(JSON.stringify({safe_native_ui_state:state}));
    throw Error('native_reply_not_rendered');
  }
  await pause(7000); // Allow native independent title and telemetry flush.
  const safe = await evaluate(`({aliasVisible:document.body.innerText.includes('alias@example.invalid'),privateVisible:document.body.innerText.includes('fictional-private@example.invalid'),reply:document.body.innerText.includes('fixture-app-response'),title:document.body.innerText.includes('Fixture title')})`);
  if(safe.privateVisible || !safe.reply) throw Error('native_ui_sensitive_or_missing');
  const regions = await evaluate(`Array.from(document.querySelectorAll('button,a,[role="button"]')).filter(e=>e.textContent.trim()==='Fixture title').map(e=>({tag:e.tagName,role:e.getAttribute('role')}))`);
  console.log(JSON.stringify({native_ui:safe,titleControlCount:regions.length}));
  if(!safe.title || regions.length<1) throw Error("native_title_not_in_navigation");
 await evaluate(`Array.from(document.querySelectorAll('button,a,[role="button"]')).find(e=>e.textContent.trim()==='Settings')?.click()`);await pause(1200);
 const settingsAlias=await evaluate(`document.body.innerText.includes('alias@example.invalid')`);if(!settingsAlias)throw Error('native_settings_alias_missing');
 await evaluate(`Array.from(document.querySelectorAll('button,a,[role="button"]')).find(e=>e.textContent.trim()==='Shared Alias' || e.textContent.includes('alias@example.invalid'))?.click()`);await pause(800);await clickText('Models');await pause(1000);
 const quotaVisible=await evaluate(`document.body.innerText.includes('Five hours') && document.body.innerText.includes('100%')`);if(!quotaVisible)throw Error('native_quota_not_rendered');console.log(JSON.stringify({native_settings_alias:settingsAlias,native_quota:quotaVisible,consentToggleUsed:consent}));
 await clickText('Customizations');await pause(500);await clickText('Customize');await pause(1500);
  if(process.env.SUBSHARE_APP_INSPECT==='1') {
   const screenshot = await command('Page.captureScreenshot',{format:'png'});
   writeFileSync(process.env.SUBSHARE_APP_SCREENSHOT,Buffer.from(screenshot.data,'base64'),{mode:0o600});
   await pause(15000);
  }
} catch(error) {
  console.error(error.message); process.exitCode=1;
} finally { socket?.close(); }
