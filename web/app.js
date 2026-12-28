const icons={
  "boiler": "M6 4Q6 2 9 2H15Q18 2 18 4V18H6ZM9 18V22M15 18V22M9 10A3 3 0 1 0 15 10A3 3 0 1 0 9 10M12 10L13 9",
  "bed": "M3 20V5M21 20V12Q21 10 18 10H11V16M3 16H21M6 10H8V12H6Z",
  "snow": "M12 2V22M3 7 21 17M3 17 21 7M9 4 12 7 15 4M9 20 12 17 15 20M3 10 7 9 6 5M18 19 17 15 21 14M3 14 7 15 6 19M18 5 17 9 21 10",
  "sofa": "M3 12V8Q3 5 6 5H18Q21 5 21 8V12 M6 16V13A2 2 0 0 0 2 13V19H22V13A2 2 0 0 0 18 13V16Z M5 19V21M19 19V21",
  "cup": "M3 6H17V14Q17 19 12 19H8Q3 19 3 14ZM17 8H19A3 3 0 0 1 19 14H17M3 22H18",
  "bath": "M2 12H22M4 12V15Q4 19 8 19H16Q20 19 20 15V12M5 12V6Q5 1 10 5L11 6M7 19V21M17 19V21"
}
const $ = s => document.querySelector(s)
const periods = {6:'6 часов',24:'Сутки',168:'Неделя',720:'30 дней',0:'3 месяца',8760:'Год',26280:'3 года',35040:'4 года'}
const fmt = n => n==null ? '—' : n.toLocaleString('ru',{minimumFractionDigits:1,maximumFractionDigits:4})+'°'
const escapeText = text => String(text).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;')
const full = t => new Date(t).toLocaleString('ru',{dateStyle:'short',timeStyle:'medium'})
let state,selected,zone,hours=24,from,to,historyData={},loading=false,dirty=false,version=0
const busy=new Set()
function age(t){
 if(!t)return 'Нет связи'
 const minutes=Math.floor((Date.now()-t)/60000)
 if(minutes<=0)return '< 1 мин'
 if(minutes<60)return minutes+' мин назад'
 return Math.floor(minutes/60)+' ч назад'
}
function plot(id,big=false){
 const points=historyData[id]?.Points||[]
 if(!points.length)return '<span class="'+(big?'empty':'spark')+'">'+(big?'Нет измерений за период':'')+'</span>'
 let low=Infinity,high=-Infinity
 for(const p of points){low=Math.min(low,p[1]);high=Math.max(high,p[1])}
 low=Math.floor(low-.05);high=Math.ceil(high+.05)
 let path='',dots='',previous
 for(const [t,v,w] of points){
  const x=Math.max(0,1000*(t-from)/(to-from)).toFixed(3)
  const y=(95-90*(v-low)/(high-low)).toFixed(2)
  const gap=!previous||t-previous>Math.max(3600000,2*(w||0))
  path+=(gap?'M':'L')+x+' '+y
  if(gap)dots+='M'+x+' '+y+'h0.01'
  previous=t
 }
 let labels=''
 if(big)for(let j=0;j<=2;j++)labels+='<span class="tick" style="top:'+(5+j*45)+'%">'+fmt(high-(high-low)*j/2)+'</span>'
 return labels+`<svg class="${big?'':'spark'}" aria-hidden="true" viewBox="0 0 1000 100" preserveAspectRatio="none">
 ${big?'<path d="M0 5H1000M0 50H1000M0 95H1000" stroke="var(--line)" vector-effect="non-scaling-stroke" stroke-dasharray="4 4"/>':''}
 <path d="${path+dots}" fill="none" stroke="currentColor" stroke-width="${points.length>4000?1:2}" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke"/></svg>`
}
function power(c){
 if(!c.Power)return ''
 const text=c.Enabled==null?'—':c.Enabled?'Вкл':'Выкл'
 return `<button class="power" role="switch" aria-label="Питание · ${escapeText(c.Name)}" aria-checked="${!!c.Enabled}" data-power="${c.ID}"
 ${!state.Writable||!c.CanPower||c.Enabled==null||busy.has(c.ID)?'disabled':''}><span>${busy.has(c.ID)?'…':text}</span><i></i></button>`
}
function stepper(c){
 if(!c.Setpoint)return ''
 const disabled=!state.Writable||!c.CanSet||c.Target==null||busy.has(c.ID)
 return `<div class="stepper">
 <button aria-label="Снизить температуру · ${escapeText(c.Name)}" data-id="${c.ID}" data-step="-1" ${disabled||c.Target<=c.Min?'disabled':''}>−</button>
 <output><em>Задано</em>${fmt(c.Target)}</output>
 <button aria-label="Повысить температуру · ${escapeText(c.Name)}" data-id="${c.ID}" data-step="1" ${disabled||c.Target>=c.Max?'disabled':''}>+</button></div>`
}
function render(){
 const label=state.Online?(state.Writable?'В сети':'Только чтение'):'Нет связи с MQTT'
 $('.stamp').textContent=(state.Demo?'Демо · ':'')+label
 $('.stamp').classList.toggle('down',!state.Online)
 $('footer').textContent=(state.Demo?'Изолированный стенд · ':'')+'Время местное · Зелёный фон — питание включено · Штриховка — нет данных'
 $('.tabs').innerHTML=[6,24,168,720,0,8760,26280,35040].map(h=>`<button aria-pressed="${hours===h}" data-period="${h}">${periods[h]}</button>`).join('')
 $('.grid').innerHTML=state.Cards.map(c=>`<div class="tile"><button class="sensor" aria-pressed="${c.ID===selected}" data-select="${c.ID}">
 <span class="name"><span class="icon"><svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round" stroke-linecap="round"><path d="${icons[c.Icon]||icons.bed}"/></svg></span>${escapeText(c.Name)}</span>
 <small class="${Date.now()-c.Updated>3600000?'stale':''}">${escapeText(age(c.Updated))}</small>
 <span class="val">${c.Setpoint?'<em>Сейчас</em>':''}${fmt(c.Value)}</span>${plot(c.ID)}
 ${c.Humidity==null?'':'<span class="hum">Влажность '+c.Humidity+'%</span>'}</button>
 ${c.Power||c.Setpoint?`<div class="controls">${stepper(c)}${power(c)}</div>`:''}</div>`).join('')
 detail()
}
const card=id=>state.Cards.find(c=>c.ID===id)
const options=(list,id)=>list.map(c=>`<option value="${c.ID}" ${c.ID===id?'selected':''}>${escapeText(c.Name)}${c.Setpoint?' · пол':''}</option>`).join('')
function detail(){
 const c=card(selected),events=[]
 const thermostats=state.Cards.filter(x=>x.Setpoint)
 const tracks=[card(zone),...state.Cards.filter(x=>x.Power&&!x.Setpoint)].filter(Boolean).map(d=>{
  const list=historyData[d.ID]?.Events||[]
  let duration=0,known=0,bars=''
  for(let j=0;j<list.length;j++){
   const [start,value]=list[j],a=Math.max(start,from),b=list[j+1]?.[0]??to
   if(value<0||b<=a)continue
   known+=b-a
   if(value===1){
    duration+=b-a
    events.push({start,name:d.Name,end:list[j+1],before:start<from,observed:list[j-1]?.[1]===-1})
   }
   bars+=`<i class="${value?'on':'idle'}" style="left:${100*(a-from)/(to-from)}%;width:${100*(b-a)/(to-from)}%" title="${full(a)} – ${full(b)}"></i>`
  }
  const name=d.Setpoint?'Пол':escapeText(d.Name)+' · реле'
  return `<div style="--tone:var(--${d.Setpoint?'heat':'water'})"><div class="row heating"><span class="key">${name}${d.Setpoint?`<select aria-label="Термостат пола" id="zone">${options(thermostats,d.ID)}</select>`:''}</span>${known?Math.floor(duration/3600000)+' ч '+Math.floor(duration/60000)%60+' мин':'Нет данных'}</div><div class="track">${bars}</div></div>`
 }).join('')
 const opened=$('details')?.open
 const ticks=6,points=historyData[selected]?.Points||[]
 const label=t=>new Date(t).toLocaleString('ru',hours&&hours<=24?{hour:'2-digit',minute:'2-digit'}:hours>=8760?{month:'short',year:'2-digit'}:{day:'2-digit',month:'2-digit'})
 $('.panel').innerHTML=`<div class="row"><h2>Температура</h2><select aria-label="Датчик" id="selected">${options(state.Cards,selected)}</select></div>
 ${c.Power?`<div class="controlrow"><div class="readings"><span><em>Сейчас</em>${fmt(c.Value)}</span>${c.Setpoint?'<span><em>Задано</em>'+fmt(c.Target)+'</span>':''}</div>${power(c)}</div>`:''}
 <div class="graph">${plot(selected,true)}<div class="tip"><span></span></div></div>
 <div class="axis">${Array.from({length:ticks+1},(_,i)=>`<span style="left:${100*i/ticks}%">${label(from+i*(to-from)/ticks)}</span>`).join('')}</div>
 ${points[0]?.[2]?'<div class="empty">Старше трёх месяцев — средние значения. Минимум и максимум в подсказке.</div>':''}
 ${tracks}<details ${opened?'open':''}><summary>Журнал нагрева · ${events.length}</summary>${events.sort((a,b)=>b.start-a.start).map(e=>`<div class="row event"><span>${escapeText(e.name)}</span><span>${e.before?'До начала периода':(e.observed?'Замечено ':'')+full(e.start)} – ${e.end?(e.end[1]<0?'Связь потеряна ':'')+full(e.end[0]):'сейчас'}</span></div>`).join('')}</details>`
 const graph=$('.graph'),tip=$('.tip')
 graph.onpointermove=graph.onpointerdown=e=>{
  if(!points.length)return
  const x=Math.max(0,Math.min(1,(e.clientX-graph.getBoundingClientRect().left)/graph.clientWidth))
  const t=from+x*(to-from)
  let a=0,b=points.length-1
  while(a<b){const m=(a+b)>>1;if(points[m][0]<t)a=m+1;else b=m}
  const p=a&&t-points[a-1][0]<points[a][0]-t?points[a-1]:points[a]
  tip.style.cssText='display:block;left:'+100*x+'%'
  tip.firstChild.style.transform=x>.5?'translateX(-100%)':'none'
  tip.firstChild.textContent=full(p[0])+' · '+fmt(p[1])+(p[2]?' ('+p[2]/60000+' мин, '+fmt(p[3])+'…'+fmt(p[4])+')':'')
 }
 graph.onpointerleave=()=>tip.style.display='none'
}
let noticeTimer
function notice(text){
 clearTimeout(noticeTimer)
 $('#notice').textContent=text
 noticeTimer=setTimeout(()=>$('#notice').textContent='',6000)
}
async function request(path){
 const r=await fetch(path)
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
let cachedPeriod,loadedAt=0
async function refresh(){
 if(loading){dirty=true;return}
 loading=true
 const key=version
 try{
  const next=await request('/api/state')
  const end=Date.now(),start=startOfPeriod(end)
  const reload=cachedPeriod!==hours||end-loadedAt>300000
  const data={}
  await Promise.all(next.Cards.map(async c=>{
   const prev=historyData[c.ID]
   const since=reload||!prev?start:Math.max(start,to-1000)
   const result=await request('/api/history?id='+c.ID+'&from='+since+'&to='+end)
   if(since>start){
    result.Points=prev.Points.filter(p=>p[0]+(p[2]||0)>=start&&p[0]<since).concat(result.Points)
    const older=prev.Events.filter(e=>e[0]<since)
    result.Events=older.concat(result.Events.filter(e=>e[0]>=since))
   }
   data[c.ID]=result
  }))
  if(key!==version)return
  state=next;from=start;to=end;historyData=data
  cachedPeriod=hours;if(reload)loadedAt=end
  selected??=state.Cards[0].ID
  zone??=state.Cards.find(c=>c.Setpoint)?.ID
  render()
 }catch(err){
  if(state){state.Writable=false;state.Online=false;render()}
  $('.stamp').textContent='Нет связи с сервером'
  console.error(err)
 }finally{
  loading=false
  if(dirty){dirty=false;refresh()}
 }
}
async function control(c,step){
 if(busy.has(c.ID)||!state.Writable)return
 const body=step?{ID:c.ID,Target:+(c.Target+step*c.Step).toFixed(6)}:{ID:c.ID,Power:!c.Enabled}
 busy.add(c.ID);render()
 try{
  const response=await fetch('/api/control',{method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify(body)})
  if(!response.ok)throw Error(response.status)
 }catch{notice(c.Name+' · Нет подтверждения. Проверьте устройство.')}
 finally{busy.delete(c.ID);refresh()}
}
function choose(id){
 selected=id
 if(card(id).Setpoint)zone=id
 render()
 $('.panel').scrollIntoView({block:'center',behavior:'smooth'})
}
document.addEventListener('click',e=>{
 const button=e.target.closest('button')
 if(!button||button.disabled)return
 const d=button.dataset
 if(d.period){hours=+d.period;version++;refresh()}
 if(d.select)choose(d.select)
 if(d.power)control(card(d.power))
 if(d.step)control(card(d.id),+d.step)
})
document.addEventListener('change',e=>{
 if(e.target.id==='zone'){zone=e.target.value;detail()}
 if(e.target.id==='selected')choose(e.target.value)
})
const stream=new EventSource('/api/events')
stream.onmessage=refresh
stream.onerror=()=>{if(state){state.Writable=false;state.Online=false;render()}}
setInterval(refresh,30000)
refresh()
