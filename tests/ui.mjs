import {spawn} from 'node:child_process'
import fs from 'node:fs'
import assert from 'node:assert/strict'
fs.mkdirSync('.tmp',{recursive:true})
const chrome=process.env.CHROME || (process.platform==='darwin'?'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome':'chromium')
const proc=spawn(chrome,['--headless','--disable-gpu','--disable-background-networking','--no-first-run','--no-default-browser-check','--user-data-dir='+process.cwd()+'/.tmp/chrome','--remote-debugging-pipe','about:blank'],{stdio:['ignore','ignore','ignore','pipe','pipe']})
let id=0,buf='',sessionId
const waiting={}
proc.stdio[4].setEncoding('utf8').on('data',s=>{
 const list=(buf+s).split('\0');buf=list.pop()
 for(const msg of list){const o=JSON.parse(msg);if(o.id)waiting[o.id](o.result);if(o.method==='Runtime.exceptionThrown')console.log(o.params.exceptionDetails.exception.description)}
})
const c=(method,params={})=>new Promise(r=>{waiting[++id]=r;proc.stdio[3].write(JSON.stringify({id,method,params,sessionId})+'\0')})
const run=async expression=>(await c('Runtime.evaluate',{expression,returnByValue:true})).result.value
const pause=t=>new Promise(r=>setTimeout(r,t))
try{
const {targetId}=await c('Target.createTarget',{url:'about:blank'})
sessionId=(await c('Target.attachToTarget',{targetId,flatten:true})).sessionId
await c('Runtime.enable')
await c('Page.enable')
await c('Page.addScriptToEvaluateOnNewDocument',{source:`
 if(!sessionStorage.testLocale)localStorage.removeItem('language')
 Object.defineProperty(navigator,'language',{value:sessionStorage.testLocale||'de-DE'})
`})
await c('Page.navigate',{url:'http://127.0.0.1:18080/'})
async function until(expression){
 for(let attempt=0;attempt<100;attempt++){
  if(await run(expression))return
  await pause(150)
 }
 throw Error('Timed out waiting for '+expression)
}
await until('window.document.querySelectorAll(".tile").length===9 && state.Writable && card("living1").Target!=null')
assert.ok(await run('state.Demo && state.Writable'))
assert.equal(await run('document.documentElement.lang'),'en')
assert.equal(await run('$("#overview-tab").textContent'),'Overview')
assert.equal(await run('report("Нужна мощность 0 Вт")'),'Required power 0 W')
await run("sessionStorage.testLocale='ru-RU'")
await c('Page.reload')
await until('document.documentElement.lang==="ru" && document.querySelectorAll(".tile").length===9')
assert.equal(await run('$("#overview-tab").textContent'),'Обзор')
async function switchLanguage(lang){
 await run(`$("#language").value="${lang}";$("#language").dispatchEvent(new Event('change'))`)
 await until(`document.documentElement.lang==="${lang}" && document.querySelectorAll(".tile").length===9 && !loading && card("living1").Target!=null`)
 assert.equal(await run('localStorage.language'),lang)
}
await switchLanguage('en')
assert.equal(await run('$("#overview-tab").textContent'),'Overview')
assert.equal(await run('document.querySelector("[data-chart=lastWeek]").textContent'),'Last week')
for(const width of [320,390,701,981,1280]){
 await c('Emulation.setDeviceMetricsOverride',{width,height:900,deviceScaleFactor:1,mobile:false})
 assert.equal(await run('document.body.scrollWidth'),width)
 assert.equal(await run('[...document.querySelectorAll(".tile,#chart-tools button")].filter(x=>x.scrollWidth>x.clientWidth).map(x=>x.textContent).join()'),'')
}
await run("$('#rules-tab').click()")
await until('document.querySelector("[data-rule]")!=null')
assert.ok(await run('$("#rules").innerText.includes("Boiler shutoff at zero power") && $("#rules").innerText.includes("Last check")'))
await run("sessionStorage.testLocale='en-US'")
await switchLanguage('ru')
await c('Emulation.clearDeviceMetricsOverride')
assert.ok(await run(`(()=>{
 const old=Date.now()-4*3600000
 const thermostat={Enabled:true,Running:'running_state',Active:true,ActiveAt:old,FreshMinutes:1}
 const boiler={Enabled:true,Watts:1500,WattTime:old}
 return isHeating(thermostat)&&isHeating(boiler)
  &&!isHeating({...thermostat,Active:false})&&!isHeating({...thermostat,Enabled:false})
  &&isHeating({...thermostat,ActiveAt:0})&&!isHeating({...thermostat,Active:null})&&!isHeating({...boiler,Watts:0})
})()`))
for(const dark of [false,true]){
 const color=await run(`(()=>{
  const c=card('living1'),original={...c},theme=document.body.className
  const tile=()=>document.querySelector('[data-select="living1"]').closest('.tile')
  try{
   document.body.classList.toggle('dark',${dark})
   Object.assign(c,{Enabled:true,Active:true,ActiveAt:Date.now()-4*3600000})
   render()
   if(!tile().classList.contains('is-heating')||!tile().textContent.includes('Нагрев'))return 'missing'
   const bg=getComputedStyle(tile()).backgroundColor
   c.ControlOffline=true
   render()
   if(!tile().classList.contains('is-offline')||tile().textContent.includes('Нагрев')||!tile().textContent.includes('Нет связи'))return 'missing offline state'
   if(getComputedStyle(tile()).backgroundColor!==(${dark}?'rgb(41, 44, 48)':'rgb(229, 231, 234)'))return 'wrong offline color'
   c.ControlOffline=false
   c.ActiveAt=0
   render()
   if(!tile().textContent.includes('Нагрев · кэш'))return 'cache'
   c.Active=false
   render()
   if(tile().classList.contains('is-heating')||tile().classList.contains('is-offline'))return 'stuck'
   c.Enabled=false
   c.Updated=0
   render()
   if(tile().classList.contains('is-offline'))return 'powered off or stale'
   return bg
  }finally{
   Object.assign(c,original)
   document.body.className=theme
   render()
  }
 })()`)
 assert.equal(color,dark?'rgb(73, 48, 29)':'rgb(255, 229, 198)')
}
// An open history request must not stall live availability updates.
await until('!loading && !readingState')
await run(`
 window.unblockChart=null
 window.originalRequest=request
 window.blockedChart=new Promise(resolve=>window.unblockChart=resolve)
 window.testOffline=false
 request=async path=>{
   if(path.startsWith('/api/history'))await window.blockedChart
   const response=await window.originalRequest(path)
   if(path==='/api/state')response.Cards.find(c=>c.ID==='living1').ControlOffline=window.testOffline
   return response
 }
 refresh()
`)
await until('loading')
await run('window.testOffline=true;refresh()')
await until(`loading && document.querySelector('[data-select="living1"]').closest('.tile').classList.contains('is-offline')`)
await run('request=window.originalRequest;window.unblockChart();refresh()')
await until('!loading&&!readingState&&!card("living1").ControlOffline')
const click=selector=>run(`document.querySelector('${selector}').click()`)
for(const width of [390,1280]){
 await c('Emulation.setDeviceMetricsOverride',{width,height:900,deviceScaleFactor:1,mobile:false})
 for(const [name,selector] of [['energy','.stats'],['devices','.surface'],['system','.stats']]){
  await click('[data-view="'+name+'"]')
  await until(`document.querySelector('#extra ${selector}')!=null`)
  assert.equal(await run('document.body.scrollWidth'),width)
  fs.writeFileSync('.tmp/'+name+'-'+width+'.png',Buffer.from((await c('Page.captureScreenshot')).data,'base64'))
 }
 await click('#overview-tab')
 await click('[data-device-menu="boiler"]')
 await until('sheet.open && !!document.querySelector("#simulation")')
 assert.ok(await run('sheet.scrollWidth<=sheet.clientWidth'))
 await click('#close-sheet')
}
await click('[data-chart="layers"]')
await click('[data-layer="humidity"]')
await click('#close-sheet')
await click('[data-select="air"]')
await until('document.querySelector(".extra-chart")!=null')
await click('[data-chart="layers"]')
await click('[data-layer="humidity"]')
await click('#close-sheet')
await click('#rules-tab')
const ruleCount=fs.readdirSync('examples/automations').filter(x=>x.endsWith('.yaml')).length
await until('document.querySelectorAll(".rule").length==='+ruleCount)
await click('[data-preview="solar-guard.yaml"]')
await until('sheet.open && $("#sheet-body").textContent.includes("Asia/Nicosia")')
assert.ok(await run('!document.querySelector("[data-replay]")'))
await click('#close-sheet')
await click('[data-preview="boiler-check.yaml"]')
await until('sheet.open && !!document.querySelector("[data-replay]")')
await click('[data-replay]')
await until('document.querySelectorAll("#replayed .stat").length===3')
await click('#close-sheet')
const toggle='[data-rule="boiler-off.yaml"]'
const original=await run(`document.querySelector('${toggle}').ariaChecked`)
assert.equal(await run('document.querySelectorAll(".checks").length'),ruleCount)
const ruleCheck=field=>`document.querySelector('${toggle}').closest('article').querySelector('.${field}-check').textContent`
const previousCheck=await run(ruleCheck('last'))
await click(toggle)
await until(`document.querySelector('${toggle}').ariaChecked!=='${original}'`)
if(original==='false'){
 await until(`${ruleCheck('last')}!==${JSON.stringify(previousCheck)} && ${ruleCheck('next')}!=='—'`)
 assert.notEqual(await run(ruleCheck('last')),await run(ruleCheck('next')))
 const result=`document.querySelector('${toggle}').closest('article').querySelector('.check-result')`
 await until(`${result}?.querySelectorAll('.check-readings span').length===2`)
 assert.match(await run(`${result}.textContent`),/Реле|реле/)
 assert.match(await run(`${result}.textContent`),/Вт|Мощность неизвестна/)
 const journal='details[data-id="boiler-off.yaml"]'
 await click(journal+' summary')
 const entry=`document.querySelector('${journal}[open] .rule-entry')`
 await until(`${entry}?.querySelectorAll('.check-readings span').length===2`)
 assert.equal(await run(`${entry}.querySelector('small').textContent`),await run(ruleCheck('last')))
 assert.equal(await run(`${entry}.querySelector('div').innerText`),await run(`${result}.innerText`))
}
for(const width of [320,390,1280]){
 await c('Emulation.setDeviceMetricsOverride',{width,height:900,deviceScaleFactor:1,mobile:false})
 assert.equal(await run('document.body.scrollWidth'),width)
 const height=await run('Math.ceil(document.querySelector("main").getBoundingClientRect().bottom)')
 const img=await c('Page.captureScreenshot',{captureBeyondViewport:true,clip:{x:0,y:0,width,height,scale:1}})
 fs.writeFileSync('.tmp/rules-'+width+'.png',Buffer.from(img.data,'base64'))
}
await click(toggle)
await until(`document.querySelector('${toggle}').ariaChecked==='${original}'`)
if(original==='false')assert.equal(await run(ruleCheck('next')),'—')
// Exercise the end of a multi-page history without waiting for 65 real checks.
await run(`window.realRequest=request
request=async path=>{
 const id='boiler-off.yaml'
 const page=seq=>({Runs:Array.from({length:Math.min(30,seq)},(_,i)=>({Seq:seq-i,Message:'Запись '+(seq-i),At:Date.now()-i*1000})),HasMore:seq>30})
 if(path.startsWith('/api/automations/journal?')){
  const q=new URL(path,location.href).searchParams
  if(q.get('id')!==id)throw Error('wrong rule')
  return page(Number(q.get('before'))-1)
 }
 const data=await realRequest(path)
 if(path==='/api/automations')Object.assign(data.Rules.find(r=>r.ID===id),page(65))
 return data
}
refreshRules()`)
const history='details[data-id="boiler-off.yaml"]'
const count=`document.querySelectorAll('${history} .rule-entry').length`
await until(count+'===30')
if(!await run(`document.querySelector('${history}').open`))await click(history+' summary')
for(const size of [60,65]){
 await click(history+' [data-more]')
 await until(count+'==='+size)
}
assert.equal(await run(`document.querySelector('${history} [data-more]')===null`),true)
assert.equal(await run(`document.querySelector('${history} .rule-entry:last-child span').innerText`),'Запись 1')
await click(history+' [data-latest]')
await until(count+'===30')
await run('request=window.realRequest; refreshRules()')
await click('#overview-tab')
const lines=()=>run('document.querySelectorAll(".graph .series").length')
await click('[data-select="air"]')
await click('[data-series="living1"]')
await click('[data-series="living2"]')
await click('[data-series="air"]')
assert.equal(await lines(),2)
await c('Page.reload')
await pause(400)
await until('document.querySelectorAll(".legend [aria-pressed=true]").length===2')
assert.deepEqual(await run('[...selected]'),['living1','living2'])
await click('[data-all]')
assert.equal(await lines(),9)
const tracks=()=>run('document.querySelectorAll(".track").length')
assert.equal(await tracks(),7)
assert.equal(await run('new Set([...document.querySelectorAll(".graph .series")].map(p=>p.getAttribute("stroke"))).size'),9)
for(const width of [320,390,701,981,1280]){
await c('Emulation.setDeviceMetricsOverride',{width,height:900,deviceScaleFactor:1,mobile:false})
const height=await run('Math.ceil(document.querySelector("main").getBoundingClientRect().bottom)')
assert.deepEqual(await run('[document.body.scrollWidth,document.querySelectorAll(".tile").length,[...document.querySelectorAll(".tile")].filter(x=>x.scrollWidth>x.clientWidth).length]'),[width,9,0])
if([390,1280].includes(width)){
const img=await c('Page.captureScreenshot',{captureBeyondViewport:true,clip:{x:0,y:0,width,height,scale:1}})
fs.writeFileSync('.tmp/'+width+'.png',Buffer.from(img.data,'base64'))
}}
// The host can sleep overnight. Check the latest readings, not a possible gap.
await run('const g=document.querySelector(".graph");g.dispatchEvent(new PointerEvent("pointermove",{clientX:g.getBoundingClientRect().right-1}))')
assert.equal(await run('[...document.querySelectorAll(".legend b")].filter(b=>b.textContent.includes("°")).length'),9)
async function graphCenter(){
 await run('graph.scrollIntoView({block:"center",behavior:"instant"})')
 return run('(()=>{const r=graph.getBoundingClientRect();return {x:r.x+r.width/2,y:r.y+r.height/2}})()')
}
await c('Input.dispatchMouseEvent',{type:'mouseWheel',...await graphCenter(),deltaX:0,deltaY:-200})
await until('zoom && zoom[1]-zoom[0]<to-from && !frame')
assert.equal(await tracks(),7)
await click('[data-zoom="0"]')
await until('!zoom&&!frame')
await c('Emulation.setDeviceMetricsOverride',{width:390,height:844,deviceScaleFactor:1,mobile:true})
await c('Emulation.setTouchEmulationEnabled',{enabled:true,maxTouchPoints:2})
const {x,y}=await graphCenter()
const pinch=(type,r)=>c('Input.dispatchTouchEvent',{type,touchPoints:r?[{id:1,x:x-r,y},{id:2,x:x+r,y}]:[]})
await pinch('touchStart',40)
await pinch('touchMove',65)
await pinch('touchMove',90)
await pinch('touchEnd',0)
await until('zoom && zoom[1]-zoom[0]<(to-from)*0.55 && !frame')
assert.equal(await tracks(),7)
await click('[data-zoom="0"]')
await until('!zoom&&!frame')
await click('.interval')
await run(`$('#start').value=$('#end').value;$('#date-form').requestSubmit()`)
assert.ok(await run('dialog.open && !!$("#range-error").textContent'))
await run(`$('#start').value=localInput(Date.now()-3*86400000);$('#end').value=localInput(Date.now()-86400000);$('#date-form').requestSubmit()`)
await until('custom && !loading && to===custom[1] && from===custom[0]')
assert.equal(await tracks(),7)
await click('[data-range]')
await run(`const on=historyData.boiler.Events.find(([t,v],i,list)=>v===1&&t>=from&&list[i+1]?.[0]-t>1200000)[0]
 $('#start').value=localInput(on+120000);$('#end').value=localInput(on+1020000);$('#date-form').requestSubmit()`)
await until('!loading && to-from===900000')
assert.ok(await run('$(".heating").textContent.includes("15 мин") && $(".track .on").style.width==="100%"'))
await click('summary')
await until('[...document.querySelectorAll(".event")].some(row=>row.textContent.includes("Бойлер")&&row.textContent.includes("До начала периода")&&row.textContent.includes("До конца периода"))')
await click('summary')
assert.equal(await run('document.body.scrollWidth'),390)
await c('Emulation.setTouchEmulationEnabled',{enabled:false})
for(const [key,duration] of Object.entries({last24:24,last48:48,lastWeek:168})){
 await click('[data-chart="'+key+'"]')
 await until(`hours===${duration}&&!custom&&!zoom&&!loading&&to-from===${duration*3600000}&&Date.now()-to<10000`)
 assert.equal(await run(`document.querySelector('[data-chart="${key}"]').getAttribute('aria-pressed')`),'true')
}
await click('[data-period="24"]')
await until('!custom&&!loading&&to-from===86400000')
await click('[data-all]')
assert.equal(await lines(),1)
assert.equal(await tracks(),1)
await click('[data-series="boiler"]')
assert.equal(await lines(),1)
await click('[data-series="kitchen"]')
assert.equal(await tracks(),2)
const orig=await run('card("living1").Target')
for(const d of [1,-1]){
 await run(`document.querySelector('[data-id="living1"][data-step="${d}"]').click()`)
 await until('!busy.size && !loading && card("living1").Target==='+(orig+(d===1?.5:0)))
 assert.equal(await run('card("living1").Target'),orig+(d===1?.5:0))
}
await run(`document.querySelector('[data-period="0"]').click()`)
await until('hours===0 && !loading && historyData.living1.Points.length>10000')
assert.equal(await lines(),2)
await click('[data-select="boiler"]')
assert.equal(await lines(),1)
console.log('period',await run('hours'),'points',await run('historyData.living1.Points.length'))
}finally{await c('Browser.close')}
