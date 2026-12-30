const icons={
  "boiler": "M6 4Q6 2 9 2H15Q18 2 18 4V18H6ZM9 18V22M15 18V22M9 10A3 3 0 1 0 15 10A3 3 0 1 0 9 10M12 10L13 9",
  "bed": "M3 20V5M21 20V12Q21 10 18 10H11V16M3 16H21M6 10H8V12H6Z",
  "snow": "M12 2V22M3 7 21 17M3 17 21 7M9 4 12 7 15 4M9 20 12 17 15 20M3 10 7 9 6 5M18 19 17 15 21 14M3 14 7 15 6 19M18 5 17 9 21 10",
  "sofa": "M3 12V8Q3 5 6 5H18Q21 5 21 8V12 M6 16V13A2 2 0 0 0 2 13V19H22V13A2 2 0 0 0 18 13V16Z M5 19V21M19 19V21",
  "cup": "M3 6H17V14Q17 19 12 19H8Q3 19 3 14ZM17 8H19A3 3 0 0 1 19 14H17M3 22H18",
  "bath": "M2 12H22M4 12V15Q4 19 8 19H16Q20 19 20 15V12M5 12V6Q5 1 10 5L11 6M7 19V21M17 19V21"
}
const $ = s => document.querySelector(s)
const periods = {6:tr('6h','6 ч'),24:tr('24h','24 ч'),48:tr('48h','48 ч'),168:tr('7d','7 д'),720:tr('30d','30 д'),0:tr('3 mo','3 мес'),8760:tr('1y','Год'),26280:tr('3y','3 года'),35040:tr('4y','4 года')}
const fmt = n => n==null ? '—' : n.toLocaleString(locale,{minimumFractionDigits:1,maximumFractionDigits:4})+'°'
const escapeText = text => String(text).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;')
const full = t => new Date(t).toLocaleString(locale,{dateStyle:'short',timeStyle:'medium'})
let state,hours=24,from,to,historyData={},loading=false,dirty=false,version=0
let selected=new Set()
const palette=['#bd4b18','#086ea4','#764ab8','#38702d','#b23472','#027971','#946110','#494bb7','#aa352e']
const color=i=>palette[i]||`hsl(${i*137.5%360} 65% 36%)`
const busy=new Set()
function age(t){
 if(!t)return tr('Waiting for data','Ждём данные')
 const minutes=Math.floor((Date.now()-t)/60000)
 if(minutes<=0)return `< 1 ${tr('min','мин')}`
 if(minutes<60)return minutes+` ${tr('min ago','мин назад')}`
 return Math.floor(minutes/60)+` ${tr('h ago','ч назад')}`
}
function line(points,low,high,tone,start,end){
 let path='',dots='',previous
 for(const [t,v,w] of points){
  const x=Math.max(0,1000*(t-start)/(end-start)).toFixed(3)
  const y=(95-90*(v-low)/(high-low)).toFixed(2)
  const gap=!previous||t-previous>Math.max(3600000,2*(w||0))
  path+=(gap?'M':'L')+x+' '+y
  if(gap)dots+='M'+x+' '+y+'h0.01'
  previous=t
 }
 return `<path class="series" d="${path+dots}" fill="none" stroke="${tone}" stroke-width="${points.length>4000?1:2}" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke"/>`
}
function plot(series,big=false,start=from,end=to){
 let low=Infinity,high=-Infinity
 for(const {points} of series)for(const p of points){
  low=Math.min(low,p[1]);high=Math.max(high,p[1])
 }
 if(!Number.isFinite(low))return big?`<span class="empty">${tr('No readings in this range','Нет измерений за период')}</span>`:'<span class="spark"></span>'
 low=Math.floor(low-.05);high=Math.ceil(high+.05)
 let labels=''
 if(big)for(let j=0;j<=2;j++)labels+='<span class="tick" style="top:'+(5+j*45)+'%">'+fmt(high-(high-low)*j/2)+'</span>'
 return labels+`<svg class="${big?'':'spark'}" aria-hidden="true" viewBox="0 0 1000 100" preserveAspectRatio="none">
 ${big?'<path d="M0 5H1000M0 50H1000M0 95H1000" stroke="var(--line)" vector-effect="non-scaling-stroke" stroke-dasharray="4 4"/>':''}
 ${series.map(({points,tone})=>points.length?line(points,low,high,tone,start,end):'').join('')}</svg>`
}
function nearest(points,t){
 if(!points.length)return
 let a=0,b=points.length-1
 while(a<b){const m=(a+b)>>1;if(points[m][0]<t)a=m+1;else b=m}
 const prev=points[a-1]
 if(prev?.[2] && t<prev[0]+prev[2])return prev
 const p=prev&&t-prev[0]<points[a][0]-t?prev:points[a]
 if(p[2]?t>=p[0]&&t<p[0]+p[2]:Math.abs(p[0]-t)<=3600000)return p
}
function offlineLabel(c){
 if(!state.Online)return `${tr('Disconnected from','Нет связи с')} MQTT`
 if(c.SensorOffline&&c.ControlOffline)return tr('Offline','Нет связи')
 if(c.SensorOffline)return c.Control&&c.Control!==c.Sensor?tr('Sensor offline','Нет связи с датчиком'):tr('Offline','Нет связи')
 if(c.ControlOffline)return c.Icon==='boiler'?tr('Relay offline','Нет связи с реле'):tr('Offline','Нет связи')
 return ''
}
function cardStatus(c){
 const offline=offlineLabel(c)
 if(offline)return '<small class="offline-label">'+offline+'</small>'
 if(c.Cached)return `<small>${tr('Cached','Кэш')}`+(c.Updated?' · '+escapeText(age(c.Updated)):'')+'</small>'
 const stale=c.Updated&&Date.now()-c.Updated>(c.FreshMinutes||30)*60000
 return '<small class="'+(stale?'stale':'')+'">'+escapeText(age(c.Updated))+'</small>'
}
function isHeating(c){
 if(offlineLabel(c)||!c.Enabled)return false
 // Devices can report only transitions. Silence does not mean idle.
 if(c.Running)return c.Active===true
 return c.Watts>0
}
function power(c){
 if(!c.Power)return ''
 const text=c.Enabled==null?'—':c.Enabled?tr('On','Вкл'):tr('Off','Выкл')
 return `<button class="power${isHeating(c)?" is-heating":""}" role="switch" aria-label="${tr('Power','Питание')} · ${escapeText(displayName(c.Name))}" aria-checked="${!!c.Enabled}" data-power="${c.ID}"
 ${!state.Writable||!c.CanPower||c.Enabled==null||busy.has(c.ID)?'disabled':''}><span>${busy.has(c.ID)?'…':text}</span><i></i></button>`
}
function stepper(c){
 if(!c.Setpoint)return ''
 const disabled=!state.Writable||!c.CanSet||c.Target==null||busy.has(c.ID)
 return `<div class="stepper">
 <button aria-label="${tr('Lower temperature','Снизить температуру')} · ${escapeText(displayName(c.Name))}" data-id="${c.ID}" data-step="-1" ${disabled||c.Target<=c.Min?'disabled':''}>−</button>
 <output><em>${tr('Target','Задано')}</em>${fmt(c.Target)}</output>
 <button aria-label="${tr('Raise temperature','Повысить температуру')} · ${escapeText(displayName(c.Name))}" data-id="${c.ID}" data-step="1" ${disabled||c.Target>=c.Max?'disabled':''}>+</button></div>`
}
function render(){
 updateTabs()
 const label=state.Online?(state.Writable?tr('Online','В сети'):tr('Read only','Только чтение')):`${tr('Disconnected from','Нет связи с')} MQTT`
 $('.stamp').textContent=(state.Demo?`${tr('Demo','Демо')} · `:'')+label
 $('.stamp').classList.toggle('down',!state.Online)
 $('footer').textContent=(state.Demo?`${tr('Isolated demo','Изолированный стенд')} · `:'')+tr('Local time · Orange means heating · Green means powered on · Grey means offline · Stripes indicate missing data','Время местное · Оранжевый — идёт нагрев · Зелёный — питание включено · Серый — нет связи · Штриховка — нет данных')
 $('.tabs').innerHTML=[6,24,48,168,720,0,8760,26280,35040].map(h=>`<button aria-pressed="${hours===h}" data-period="${h}">${periods[h]}</button>`).join('')+`<button data-range aria-pressed="${!!custom}">${tr('Custom range','Свой период')}</button>`
 $('.grid').innerHTML=state.Cards.map(c=>`<div class="tile${offlineLabel(c)?" is-offline":isHeating(c)?" is-heating":""}"><button class="sensor" aria-pressed="${selected.has(c.ID)}" data-select="${c.ID}">
 <span class="name"><span class="icon"><svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round" stroke-linecap="round"><path d="${icons[c.Icon]||icons.bed}"/></svg></span>${escapeText(displayName(c.Name))}</span>
 ${cardStatus(c)}
 <span class="val">${c.SensorOffline||c.Cached||!state.Online?`<em>${tr('Last','Последнее')}</em>`:c.Setpoint?`<em>${tr('Now','Сейчас')}</em>`:''}${fmt(c.Value)}</span>${plot([{points:dayPoints(c),tone:"currentColor"}],false,Date.now()-86400000,Date.now())}
 ${c.Watts==null?'':'<span class="hum">'+c.Watts+` ${tr('W','Вт')}</span>`}
 ${c.Humidity==null?'':`<span class="hum">${tr('Humidity','Влажность')} `+c.Humidity+'%</span>'}</button>
 ${tileSummary(c)}
 ${c.Power||c.Setpoint?`<div class="controls">${stepper(c)}${c.Power?'<button class="more" data-device-menu="'+c.ID+'">'+(c.Icon==="boiler"?tr('Heat & timer','Нагрев и таймер'):tr('Controls','Управление'))+' ↗</button>':""}${power(c)}</div>`:''}</div>`).join('')
 rooms()
 detail()
}
const card=id=>state.Cards.find(c=>c.ID===id)
function visiblePoints(points,start,end){
 if(!zoom)return points
 let lo=0,hi=points.length
 while(lo<hi){
  const mid=(lo+hi)>>1
  if(points[mid][0]<start)lo=mid+1
  else hi=mid
 }
 if(lo && points[lo-1][0]+(points[lo-1][2]||0)>start)lo--
 let right=lo
 while(right<points.length && points[right][0]<=end)right++
 return points.slice(lo,right)
}
function detail(){
 const [from,to]=windowRange()
 const series=state.Cards.map((c,i)=>({...c,tone:color(i),points:visiblePoints(historyData[c.ID].Points,from,to)}))
 const chosen=series.filter(c=>selected.has(c.ID))
 const c=chosen.length===1?chosen[0]:null
 const events=[]
 const tracks=chosen.filter(d=>d.Setpoint||d.Power).map(d=>{
  const list=historyData[d.ID]?.Events||[]
  let duration=0,known=0,bars=''
  for(let j=0;j<list.length;j++){
   const [start,value]=list[j],a=Math.max(start,from),b=Math.min(to,list[j+1]?.[0]??to)
   if(start>=to)break
   if(value<0||b<=a)continue
   known+=b-a
   if(value===1){
    duration+=b-a
    events.push({start,name:displayName(d.Name),end:list[j+1]?.[0]<=to?list[j+1]:null,before:start<from,observed:j===0||list[j-1]?.[1]===-1})
   }
   bars+=`<i class="${value?'on':'idle'}" style="left:${100*(a-from)/(to-from)}%;width:${100*(b-a)/(to-from)}%" title="${full(a)} – ${full(b)}"></i>`
  }
  const name=escapeText(displayName(d.Name))+(d.Setpoint?` · ${tr('floor','пол')}`:` · ${tr('relay','реле')}`)
  return `<div style="--tone:${d.tone}"><div class="row heating"><span class="key">${name}</span>${known?Math.floor(duration/3600000)+` ${tr('h','ч')} `+Math.floor(duration/60000)%60+` ${tr('min','мин')}`:tr('No data','Нет данных')}</div><div class="track">${bars}</div></div>`
 }).join('')
 const opened=$('.chart-bottom details')?.open
 const ticks=6
 const span=to-from
 const clock=new Intl.DateTimeFormat(locale,{hour:'2-digit',minute:'2-digit',second:span<360000?'2-digit':undefined})
 const date=new Intl.DateTimeFormat(locale,span>300*86400000?{month:'short',year:'2-digit'}:{day:'2-digit',month:'2-digit'})
 const withDates=span>86400000&&span<6*86400000
 const label=t=>withDates?date.format(t)+'<br>'+clock.format(t):span<=86400000?clock.format(t):date.format(t)
 $('.chart-top').innerHTML=`<div class="row"><h2>${tr('Temperature','Температура')}</h2><button class="all" data-all aria-pressed="${chosen.length===series.length}">${tr('All','Все')} · ${series.length}</button></div>
 <div class="legend" role="group" aria-label="${tr('Chart sensors','Датчики на графике')}">${series.map(d=>`<button data-series="${d.ID}" aria-pressed="${selected.has(d.ID)}" style="--tone:${d.tone}">
 <span>${escapeText(displayName(d.Name))}${d.Setpoint?` · ${tr('floor','пол')}`:''}</span><b>${selected.has(d.ID)?fmt(d.points.at(-1)?.[1]):''}</b></button>`).join('')}</div>
 <div class="chart-toolbar">
 <button data-range class="interval">${rangeLabel(from)} — ${rangeLabel(to)}</button>
 <div class="zoom-buttons"><button data-zoom="2" aria-label="${tr('Zoom out','Отдалить')}" ${zoom?'':'disabled'}>−</button><button data-zoom="0" ${zoom?'':'disabled'}>${tr('Reset','Сбросить')}</button><button data-zoom="0.5" aria-label="${tr('Zoom in','Приблизить')}" ${span<=60000?'disabled':''}>+</button></div>
 </div>
 <div class="cursor-time">${chosen.length} ${tr('of','из')} ${series.length} · ${tr('Scroll or pinch to zoom','Масштаб колесом или двумя пальцами')}</div>
 ${c?.Power?`<div class="controlrow"><div class="readings"><span><em>${offlineLabel(c)||tr('Now','Сейчас')}</em>${fmt(c.Value)}</span>${c.Setpoint?`<span><em>${tr('Target','Задано')}</em>`+fmt(c.Target)+'</span>':''}</div>${power(c)}</div>`:''}
 `
 $('.graph').innerHTML=`${plot(chosen,true,from,to)}<div class="tip"><span></span></div>`
 $('.chart-bottom').innerHTML=`
 <div class="axis ${withDates?'two-lines':''}">${Array.from({length:ticks+1},(_,i)=>`<span style="left:${100*i/ticks}%">${label(from+i*(to-from)/ticks)}</span>`).join('')}</div>
 ${chosen.some(d=>d.points[0]?.[2])?`<div class="empty">${tr('Readings older than three months are averaged. Hover or tap for the minimum and maximum','Старше трёх месяцев — средние значения. Минимум и максимум в подсказке')}.</div>`:''}
 ${tracks}<details ${tracks?'':'hidden'} ${opened?'open':''}><summary>${tr('Heating log','Журнал нагрева')} · ${events.length}</summary></details>`
 const journal=$('.chart-bottom details')
 function showJournal(){
  if(!journal.open||journal.childElementCount>1)return
  journal.insertAdjacentHTML('beforeend',events.sort((a,b)=>b.start-a.start).map(e=>`<div class="row event"><span>${escapeText(displayName(e.name))}</span><span>${e.before?tr('Before start','До начала периода'):(e.observed?`${tr('Observed','Замечено')} `:'')+full(e.start)} – ${e.end?(e.end[1]<0?`${tr('Connection lost','Связь потеряна')} `:'')+full(e.end[0]):(zoom||custom?tr('Through end','До конца периода'):tr('now','сейчас'))}</span></div>`).join(''))
 }
 journal.ontoggle=showJournal
 showJournal()
 chartExtras(chosen,from,to)
 const tip=$('.tip')
 const caption=$('.cursor-time'),defaultCaption=caption.textContent
 const values=chosen.map(d=>document.querySelector('[data-series="'+d.ID+'"] b'))
 graph.onpointermove=graph.onpointerdown=e=>{
  if(gesture||pinned)return
  const x=fraction(e.clientX)
  const t=from+x*(to-from);cursor=Math.round(t)
  tip.style.cssText='display:block;left:'+100*x+'%'
  caption.textContent=full(t)
  tip.firstChild.hidden=true
  chosen.forEach((d,i)=>{
   const p=nearest(d.points,t)
   values[i].textContent=fmt(p?.[1])
   if(!p)return
   if(p[2])values[i].textContent+=' ('+fmt(p[3])+'…'+fmt(p[4])+')'
   if(c){
    tip.firstChild.hidden=false
    tip.firstChild.style.transform=x>.5?'translateX(-100%)':'none'
    tip.firstChild.textContent=full(p[0])+' · '+fmt(p[1])+(p[2]?' ('+p[2]/60000+` ${tr('min','мин')})`:'')
   }
  })
 }
 graph.onpointerleave=e=>{
  if(e.pointerType==='touch'||pinned)return
  tip.style.display='none'
  caption.textContent=defaultCaption
  chosen.forEach((d,i)=>values[i].textContent=fmt(d.points.at(-1)?.[1]))
 }
}
let noticeTimer
function notice(text){
 clearTimeout(noticeTimer)
 $('#notice').textContent=text
 noticeTimer=setTimeout(()=>$('#notice').textContent='',6000)
}
async function request(path){
 const r=await fetch(path,{signal:AbortSignal.timeout(path==='/api/state'?8000:30000)})
 if(!r.ok)throw Error(r.status)
 return r.json()
}
function startOfPeriod(end){
 if(hours)return end-hours*3600000
 const d=new Date(end),day=d.getUTCDate()
 d.setUTCDate(1)
 d.setUTCMonth(d.getUTCMonth()-3)
 d.setUTCDate(Math.min(day,new Date(Date.UTC(d.getUTCFullYear(),d.getUTCMonth()+1,0)).getUTCDate()))
 return +d
}
let cachedPeriod,loadedAt=0,readingState=false,historyDirty=false
// A slow or failed chart request must never hold back device status.
async function refresh(){
 if(readingState){dirty=true;return}
 readingState=true
 try{
  state=await request('/api/state')
  for(const c of state.Cards){if(!historyData[c.ID]){historyData[c.ID]={Points:[],Events:[]};loadedAt=0}}
  if(!to){to=Date.now();from=startOfPeriod(to)}
  if(!selected.size){
   try{selected=new Set(JSON.parse(localStorage.getItem('chart')||'[]').filter(id=>card(id)))}catch{}
  }
  selected=new Set([...selected].filter(id=>card(id)))
  if(!selected.size)selected.add(state.Cards[0].ID)
  render()
  refreshHistory()
 }catch(err){
  if(state){state.Writable=false;state.Online=false;render()}
  $('.stamp').textContent=tr('Server offline','Нет связи с сервером')
  console.error(err)
 }finally{
  readingState=false
  if(dirty){dirty=false;refresh()}
 }
}
async function refreshHistory(){
 if(loading){historyDirty=true;return}
 loading=true
 const key=version,next=state
 try{
  const frozen=custom || (zoom && cachedPeriod===key ? [from,to] : null)
  const end=frozen?.[1]??Date.now(),start=frozen?.[0]??startOfPeriod(end)
  const reload=cachedPeriod!==key||Date.now()-loadedAt>300000
  const data={}
  await Promise.all(next.Cards.map(async c=>{
   const prev=historyData[c.ID]
   if(frozen&&!reload&&prev){data[c.ID]=prev;return}
   const since=reload||!prev?start:Math.max(start,to-1000)
   const result=await request('/api/history?id='+c.ID+'&from='+since+'&to='+end)
   if(since>start){
    result.Points=prev.Points.filter(p=>p[0]+(p[2]||0)>=start&&p[0]<since).concat(result.Points)
    const older=prev.Events.filter(e=>e[0]<since)
    result.Events=older.concat(result.Events.filter(e=>e[0]>=since))
   }
   data[c.ID]=result
  }))
  if(key!==version||state.Cards.some(c=>!data[c.ID]))return
  if(cachedPeriod!==key)zoom=null
  from=start;to=end;historyData=data;loadDay()
  cachedPeriod=key;if(reload)loadedAt=Date.now()
  render()
 }catch(err){
  notice(tr('Could not refresh history','Не удалось обновить историю'))
  console.error(err)
 }finally{
  loading=false
  if(historyDirty){historyDirty=false;refreshHistory()}
 }
}
async function control(c,step){
 if(busy.has(c.ID)||!state.Writable)return
 const body=step?{ID:c.ID,Target:+(c.Target+step*c.Step).toFixed(6)}:{ID:c.ID,Power:!c.Enabled}
 busy.add(c.ID);render()
 try{
  const response=await fetch('/api/control',{method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify(body)})
  if(!response.ok)throw Error(response.status)
 }catch{notice(displayName(c.Name)+` · ${tr('No confirmation. Check the device','Нет подтверждения. Проверьте устройство')}.`)}
 finally{busy.delete(c.ID);refresh()}
}
function showSeries(ids){
 selected=new Set(ids)
 try{localStorage.setItem('chart',JSON.stringify(ids))}catch{}
 document.querySelectorAll('[data-select]').forEach(el=>el.setAttribute('aria-pressed',selected.has(el.dataset.select)))
 detail()
}
function choose(id){
 showSeries([id])
 $('.panel').scrollIntoView({block:'center',behavior:'smooth'})
}
document.addEventListener('click',e=>{
 const button=e.target.closest('button')
 if(!button||button.disabled)return
 const d=button.dataset
 if(d.period)changePeriod(+d.period,null)
 if(d.range!==undefined)openRange()
 if(d.zoom!==undefined)scaleBy(+d.zoom,0.5)
 if(d.select)choose(d.select)
 if(d.all!==undefined){
  showSeries(selected.size===state.Cards.length?[...selected].slice(0,1):state.Cards.map(c=>c.ID))
  $('[data-all]').focus({preventScroll:true})
 }
 if(d.series){
  if(selected.has(d.series)&&selected.size===1)return
  showSeries(selected.has(d.series)?[...selected].filter(id=>id!==d.series):[...selected,d.series])
  $('[data-series="'+d.series+'"]').focus({preventScroll:true})
 }
 if(d.power)control(card(d.power))
 if(d.step)control(card(d.id),+d.step)
})
// The loaded period and visible window are separate. Zoom never discards
// history, and a live refresh must not reset a historical selection.
let custom=null,zoom=null,gesture=null,frame=0
const graph=$('.graph')
const dialog=$('#dates')
const windowRange=()=>zoom??[from,to]
const fraction=x=>Math.min(1,Math.max(0,(x-graph.getBoundingClientRect().left)/graph.clientWidth))
const localInput=t=>{
 const d=new Date(t)
 return new Date(t-d.getTimezoneOffset()*60000).toISOString().slice(0,16)
}
const rangeLabel=t=>new Date(t).toLocaleString(locale,{dateStyle:'short',timeStyle:'short'})
function openRange(){
 const [a,b]=windowRange()
 $('#start').value=localInput(a)
 $('#end').value=localInput(b)
 $('#end').max=localInput(Date.now())
 $('#range-error').textContent=''
 dialog.showModal()
}
function changePeriod(preset,range){
 hours=preset
 custom=range
 zoom=gesture=null;pinned=compareAt=cursor=0
 version++
 refresh()
}
$('#date-form').onsubmit=e=>{
 e.preventDefault()
 const a=Date.parse($('#start').value),b=Date.parse($('#end').value)
 if(!(a>0 && a<b && b<=Date.now())||b-a>3660*86400000){
  $('#range-error').textContent=`${tr('Choose a start before the end, up to 10 years apart, with no future dates','Выберите начало раньше конца и период до 10 лет, без будущих дат')}.`
  return
 }
 dialog.close()
 changePeriod(null,[a,b])
}
$('#cancel-range').onclick=()=>dialog.close()

function setViewport(anchor,position,width){
 const wasZoomed=!!zoom
 const span=Math.min(to-from,Math.max(60000,Math.round(width)))
 const start=Math.min(to-span,Math.max(from,Math.round(anchor-position*span)))
 zoom=span===to-from?null:[start,start+span]
 if(wasZoomed&&!zoom&&!custom)refresh()
 if(!frame)frame=requestAnimationFrame(()=>{frame=0;detail()})
}
function scaleBy(factor,x){
 const [a,b]=windowRange()
 setViewport(a+x*(b-a),x,factor?(b-a)*factor:to-from)
}
graph.addEventListener('wheel',e=>{
 if(!state||!e.deltaY)return
 e.preventDefault()
 const delta=e.deltaY*(e.deltaMode===0?1:32)
 scaleBy(Math.exp(Math.max(-0.7,Math.min(0.7,delta/400))),fraction(e.clientX))
},{passive:false})

function beginGesture(x,distance){
 const [a,b]=windowRange()
 gesture={anchor:a+fraction(x)*(b-a),width:b-a,distance}
}
function moveGesture(x,distance){
 setViewport(gesture.anchor,fraction(x),gesture.width*gesture.distance/distance)
}
graph.addEventListener('pointerdown',e=>{
 if(e.pointerType!=='mouse'||e.button!==0||!zoom)return
 graph.setPointerCapture(e.pointerId)
 beginGesture(e.clientX,1)
})
graph.addEventListener('pointermove',e=>{
 if(gesture&&e.pointerType==='mouse'&&graph.hasPointerCapture(e.pointerId))moveGesture(e.clientX,1)
})
graph.addEventListener('lostpointercapture',()=>{gesture=null})
function pinch(e){
 if(e.touches.length!==2){gesture=null;return}
 e.preventDefault()
 const [a,b]=e.touches
 const x=(a.clientX+b.clientX)/2
 const distance=Math.max(1,Math.hypot(a.clientX-b.clientX,a.clientY-b.clientY))
 if(!gesture||e.type==='touchstart')beginGesture(x,distance)
 else moveGesture(x,distance)
}
graph.addEventListener('touchstart',pinch,{passive:false})
graph.addEventListener('touchmove',pinch,{passive:false})
graph.addEventListener('touchend',()=>{gesture=null})
graph.addEventListener('touchcancel',()=>{gesture=null})

const stream=new EventSource('/api/events')
stream.onmessage=()=>{if(document.readyState!=='loading')refresh()}
stream.onerror=()=>{if(state){state.Writable=false;state.Online=false;render()}}
setInterval(refresh,30000)
window.addEventListener('DOMContentLoaded',refresh)
window.addEventListener('online',refresh)
window.addEventListener('pageshow',e=>{if(e.persisted)refresh()})
document.addEventListener('visibilitychange',()=>{if(!document.hidden)refresh()})
