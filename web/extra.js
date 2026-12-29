const sheet=$('#sheet'),extra=$('#extra'),esc=escapeText
const num=v=>v==null?'—':Number(v).toLocaleString('ru',{maximumFractionDigits:2})
const bytes=v=>num(v/1048576)+' МиБ'
const stamp=t=>t?full(t):'—'
const stats=items=>'<div class="stats">'+items.map(([k,v])=>`<div class="stat"><small>${esc(k)}</small><b>${esc(v)}</b></div>`).join('')+'</div>'
const record=(k,v)=>`<div class="record"><span>${esc(k)}</span><strong>${esc(v)}</strong></div>`
const jsonBlock=o=>'<pre>'+esc(JSON.stringify(o,null,2))+'</pre>'
const option=(id,op,text,min=0)=>`<button data-manage="${esc(id)}" data-op="${op}" data-min="${min}">${esc(text)}</button>`
let daily={},dailyAt=0,room='',view='',detailsData,energyPeriod='today'
function saveFile(filename,body,type){
 const a=document.createElement('a')
 a.href=URL.createObjectURL(new Blob([body],{type}));a.download=filename;a.click()
 setTimeout(()=>URL.revokeObjectURL(a.href),3000)
}
function popup(title,body){
 $('#sheet h2').textContent=title
 $('#sheet-body').innerHTML=body
 if(!sheet.open)sheet.showModal()
}
$('#close-sheet').onclick=()=>sheet.close()
function applyTheme(){
 const mode=localStorage.getItem('theme')||'auto'
 document.body.classList.toggle('dark',mode==='dark'||mode==='auto'&&matchMedia('(prefers-color-scheme: dark)').matches)
 $('#theme').title='Тема · '+({auto:'как в системе',dark:'тёмная',light:'светлая'})[mode]
}
applyTheme()
matchMedia('(prefers-color-scheme: dark)').onchange=applyTheme
$('#theme').onclick=()=>{
 localStorage.setItem('theme',({auto:'dark',dark:'light',light:'auto'})[localStorage.getItem('theme')||'auto']);applyTheme();notice($('#theme').title)
}
async function loadDay(){
 if(Date.now()-dailyAt<180000)return
 dailyAt=Date.now()
 const end=Date.now()
 try{
  const result=await Promise.all(state.Cards.map(async c=>[c.ID,(await request('/api/history?id='+c.ID+'&from='+(end-86400000)+'&to='+end)).Points]))
  daily=Object.fromEntries(result)
  if(state)render()
 }catch{dailyAt=0}
}
function dayPoints(c){
 if(hours===24&&!custom)return historyData[c.ID].Points
 return daily[c.ID]||[]
}
function tileSummary(c){
 const ps=dayPoints(c),now=Date.now()
 const old=nearest(ps,now-3600000)
 let min=Infinity,max=-Infinity
 for(const [,v] of ps){min=Math.min(v,min);max=Math.max(v,max)}
 const trend=old&&Math.abs(old[0]-now+3600000)<900000&&c.Value!=null&&now-c.Updated<1800000?c.Value-old[1]:null
 const cached=!(c.Running?c.ActiveAt:c.WattTime)
 const heating=isHeating(c)?'<b class="trend">'+(cached?'Нагрев · кэш':'Нагрев')+'</b>':''
 const hold=state.Overrides?.[c.ID]
 return `<div class="meta">${ps.length?'24 ч · '+fmt(min)+' – '+fmt(max):'Нет истории'}${trend!=null?'<span class="trend">'+(trend>0?'↑ ':trend<0?'↓ ':'→ ')+fmt(Math.abs(trend))+'/ч</span>':''}${heating}
 ${hold?.Until>now?'<br>Вручную · '+(hold.Until>now+864000000?'до отмены':full(hold.Until)):''}
 ${hold?.Stop?'<br>Отключение · '+full(hold.Stop):''}</div>`
}
function rooms(){
 const names=[...new Set(state.Cards.map(c=>c.Room).filter(Boolean))]
 if(!names.includes(room))room=''
 $('#room-list').innerHTML=names.length?['',...names].map(x=>`<button data-room="${esc(x)}" aria-pressed="${x===room}">${esc(x||'Все комнаты')}</button>`).join(''):''
 document.querySelectorAll('.tile').forEach((el,i)=>el.hidden=!!room&&state.Cards[i].Room!==room)
}
async function manage(ID,Op,Minutes=0,Target=0){
 const res=await fetch('/api/manage',{method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify({ID,Op,Minutes,Target})})
 if(!res.ok)throw Error(await res.text())
 if(Op==='preview')return res.json()
 sheet.close();if(!rulePanel.hidden)refreshRules();refresh()
}
async function deviceMenu(c,rate=0,target=0){
 const id=c.ID
 let html=state.Writable?`<h3>Ручное управление</h3><div class="meta">Приостановить обычные правила. Защитные отключения останутся активны.</div><div class="tools">
 ${[30,60,120].map(m=>option(id,'hold',m+' мин',m)).join('')}${state.Automations?option(id,'next','До расписания'):''}${option(id,'tomorrow','До завтра')}${option(id,'indefinite','До отмены')}${option(id,'resume','Снять паузу и таймер')}</div>`:'<small>Только чтение</small>'
 if(c.Icon!=='boiler'){popup(c.Name,html);return}
 const [data,rules]=await Promise.all([request('/api/analysis?id='+id+'&rate='+rate+'&target='+target),state.Automations?request('/api/automations'):null])
 target=data.Target
 const plans=rules?.Rules.filter(r=>r.Device===id&&r.Valid&&r.Heating)||[]
 const e=data.Energy,cycles=e.Cycles||[],last=cycles.filter(x=>x.Complete).at(-1)
 const eta=c.Value==null||Date.now()-c.Updated>1800000?null:Math.ceil(rate?Math.max(0,target-c.Value)*rate:data.Estimate)
 const plan=plans.find(r=>r.Enabled)
 html=stats([['До '+target+' °C',eta==null?'—':eta+' мин'],['При старте сейчас',eta==null?'—':new Date(Date.now()+eta*60000).toLocaleTimeString('ru',{timeStyle:'short'})],['Коэффициент',data.Model],['Изменение за час',data.Cooling==null?'—':num(-data.Cooling)+' °C']])+
 `<div class="meta">${data.N>=3?'Медиана · '+data.N+' циклов':'Мало циклов · резервный коэффициент'}${plan?.Planned?' · Включение '+full(plan.Planned)+' через '+Math.max(0,Math.ceil((plan.Planned-Date.now())/60000))+' мин':''}</div>
 ${state.Writable&&c.CanPower?`<div class="tools"><button data-now="${id}" ${c.Enabled?'disabled':''}>Нагреть сейчас</button>${[30,60,90].map(m=>option(id,'timer','На '+m+' мин',m)).join('')}</div><small>Таймер зависит от доступности LightHA и сети. При отсутствии подтверждения проверьте реле.</small>`:''}
 ${plans.map(r=>`<h3>${esc(r.Name)}</h3><div class="tools">${option(r.ID,'today','Пропустить сегодня')}${option(r.ID,'target','Цель на сегодня…')}</div>`).join('')}`+html+
 `${(data.Bands||[]).map(b=>record(b.Low+'–'+b.High+' °C · циклов '+b.Count,num(b.Rate)+' мин/°C')).join('')}<h3>Расчёт на истории · 30 дней</h3><p class="meta">Оценка для температуры на момент расчёта. Риск опоздания рассчитан по модели нагрева. Изменения расхода воды не учтены.</p>
 <form id="simulation" class="tools" data-id="${id}"><label>мин/°C <input id="rate" type="number" step=".01" min="1" max="30" value="${(rate||data.Rate).toFixed(2)}"></label><label>Цель °C <input id="goal" type="number" min="10" max="90" value="${target}"></label><button>Сравнить</button></form>
 <details><summary>Прогноз к ${data.Ready} · дней с риском ${(data.Simulation||[]).filter(d=>d.Late).length}</summary>
 ${(data.Simulation||[]).reverse().map(d=>record(d.Day+' · '+fmt(d.Temperature),d.Start+' · '+num(d.Minutes)+' мин · YAML '+num(d.BaseMinutes)+' мин'+(d.Late?' · риск':''))).join('')}</details>
 <details><summary>Циклы · ${cycles.length}${last?' · последний '+num((last.End-last.Start)/60000)+' мин':''}</summary>
 ${cycles.reverse().map(x=>record(full(x.Start)+' · '+num((x.End-x.Start)/60000)+' мин',num(x.KWh)+' кВт·ч'+(state.Tariff?' · '+num(x.Cost)+' ₽':'')+(x.Usable?' · '+num(x.Rate)+' мин/°C':''))).join('')}</details>`
 popup(c.Name,html)
 $('#simulation').onsubmit=ev=>{ev.preventDefault();deviceMenu(c,+$('#rate').value,+$('#goal').value).catch(()=>notice('Ошибка расчёта'))}
}
function interval(which){
 const now=Date.now(),d=new Date(now);d.setHours(0,0,0,0)
 if(which==='yesterday'){const end=+d;d.setDate(d.getDate()-1);return [+d,end]}
 if(which==='month'||which==='previous'){d.setDate(1);if(which==='previous'){const end=+d;d.setMonth(d.getMonth()-1);return [+d,end]}}
 return [+d,now]
}
async function energyView(){
 let [start,end]=energyPeriod==='custom'?windowRange():interval(energyPeriod)
 const controls='<div class="tools">'+Object.entries({today:'Сегодня',yesterday:'Вчера',month:'Месяц',previous:'Прошлый месяц',custom:'Период с графика'}).map(([v,k])=>`<button data-energy="${v}" aria-pressed="${v===energyPeriod}">${k}</button>`).join('')+'</div>'
 if(end-start>93*86400000)return controls+'Выберите на графике период до 93 дней'
 const items=await request('/api/analysis?from='+start+'&to='+end)
 const sum=k=>items.reduce((x,y)=>x+y[k],0)
 return controls+`<p class="meta">${full(start)} — ${full(end)} · стоимость по тарифам дома</p>`+
 stats([['Расход',num(sum('KWh'))+' кВт·ч'],['Стоимость',state.Tariff?num(sum('Cost'))+' ₽':'Нет тарифа'],['Включения',items.reduce((s,x)=>s+(x.Cycles?.length||0),0)]])+
 items.map(x=>`<div class="surface">${record(x.Name,num(x.Hours)+' ч · '+(x.Estimated&&!card(x.ID)?.RatedWatts?'мощность не задана':num(x.KWh)+' кВт·ч'+(state.Tariff?' · '+num(x.Cost)+' ₽':'')))}<small>${x.Estimated?'Оценка по паспортной мощности':'Показания мощности · покрытие '+num(x.Coverage*100)+'%'} · циклов ${x.Cycles?.length||0} · короткие догревы ${num(x.Maintenance)} кВт·ч</small></div>`).join('')
}
async function showView(name){
 view=name;switchTab(false);$('#overview').hidden=true;extra.hidden=false
 document.querySelectorAll('#nav button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.view===name)))
 const title={system:'Система',energy:'Энергия',devices:'Устройства'}[name]
 extra.innerHTML='<h1>'+title+'</h1><p class="meta">Загрузка…</p>'
 let body=''
 if(name==='energy')body=await energyView()
 else{
 const s=await request('/api/system')
 if(view!==name)return
 detailsData=s
 if(name==='devices'){
 body='<p class="meta">Zigbee2MQTT · '+s.Devices.length+' устройств</p>'+s.Devices.map((d,i)=>`<div class="surface"><div class="row"><h2>${esc(d.Name)}</h2><small>${d.Available===false?'Недоступно':d.Last?esc(age(d.Last)):'Нет данных'}</small></div>
 <p class="meta">${esc([d.Vendor,d.Model,d.IEEE].filter(Boolean).join(' · '))} · ${esc(d.Cards?.join(', ')||'Нет в конфиге')}</p>
 ${record('Батарея · LQI',num(d.Battery)+'% · '+num(d.LQI))}
 ${record('Сообщений в минуту',num(d.Count*60000/(Date.now()-s.Started)))}
 <div class="tools"><button data-zig="${i}">История связи</button></div>
 <details><summary>Последние данные и свойства</summary>${jsonBlock(d.Payload)}${jsonBlock(s.Inventory[i].Definition)}</details></div>`).join('')
 }else{
 const logs=await request('/api/log')
 body=`<div class="tools"><button data-export>Экспорт диагностики</button><button data-wall>Настенный режим</button><button data-view="system">Обновить</button></div>`+
 Object.values(s.Alerts||{}).map(v=>'<p class="problem">'+esc(v)+'</p>').join('')+
 stats([['MQTT',s.MQTT?'В сети':'Отключён'],['Zigbee2MQTT',s.Bridge?'В сети':'Отключён'],['Память Go',bytes(s.Memory)],['Свободно',bytes(s.Free)],['Поток',num(s.Messages*60000/(Date.now()-s.Started))+' / мин'],['Запуск',stamp(s.Started)]])+
 '<div class="surface">'+[['Версия',s.Version+' · '+(s.Commit||'без SHA')+' · '+s.Go],['Новых показаний за сутки',num(s.SamplesDay)],['Рост базы с запуска',bytes(s.Growth)],['Показания',num(s['count(*)'])+' · агрегатов '+num(s.Buckets)],['Первое · последнее',stamp(s['min(t)'])+' — '+stamp(s['max(t)'])],...Object.keys(s).filter(k=>k.endsWith('.db')).map(k=>[k,bytes(s[k])+' · WAL '+bytes(s[k+'-wal'])]),['Агрегация',stamp(s.Compact)],['Очистка журнала',stamp(s.Prune)],['SQLite',s.Integrity||'Проверка ожидается'],['Резервная копия',s.Backup||'—'],['Конфигурация',s.ConfigError||'OK']].map(x=>record(...x)).join('')+
 '<details><summary>Эффективная конфигурация</summary>'+jsonBlock(state.Cards)+'</details></div><h2>Команды и события</h2><div class="surface">'+logs.map(x=>record(full(x.At)+' · '+x.Source+' · '+x.Device,x.Message)).join('')+'</div>'
 }
 }
 if(view===name&&!extra.hidden)extra.innerHTML='<h1>'+title+'</h1>'+body
}
document.addEventListener('click',async ev=>{
 const b=ev.target.closest('button');if(!b)return
 const d=b.dataset
 try{
 if(d.view)await showView(d.view)
 if(d.room!=null){room=d.room;rooms()}
 if(d.energy){energyPeriod=d.energy;await showView('energy')}
 if(d.deviceMenu)await deviceMenu(card(d.deviceMenu))
 if(d.now){sheet.close();const c=card(d.now);if(c.Enabled===false)await control(c)}
 if(d.manage){
  const t=d.op==='target'?Number(prompt('Цель на сегодня, °C','50')):0
  if(d.op==='target'&&!t)return
  b.disabled=true;await manage(d.manage,d.op,+d.min,t)
 }
 if(d.preview){
  const data=await manage(d.preview,'preview')
  const r=(await request('/api/automations')).Rules.find(x=>x.ID===d.preview)
  popup('Проверка без отправки',checkDetails(data.Result)+(r.Thermostat?'':'<div class="tools"><button data-replay="'+esc(r.ID)+'">На истории за 7 дней</button></div><div id="replayed"></div>')+'<p class="meta">Действующий YAML · '+stamp(r.Loaded)+' · '+esc(r.Revision)+'</p><pre>'+esc(data.YAML)+'</pre>')
 }
 if(d.replay){
  b.disabled=true
  const x=await request('/api/replay?'+new URLSearchParams({id:d.replay,days:7}))
  $('#replayed').innerHTML=stats([['Проверки',x.Checks],['Запуски',x.Fires],['Нет данных',x.Missing]])+'<p class="meta">По записанным состояниям, без отправки команд и моделирования их последствий. До 50 примеров.</p>'+(x.Examples||[]).map(l=>record(full(l.At),l.Message)).join('')
 }
 const jump=b.closest('[data-jump]')
 if(jump){const t=+jump.dataset.jump;switchTab(false);changePeriod(null,[t-3600000,Math.min(Date.now(),t+3600000)]);if(card(jump.dataset.device))choose(jump.dataset.device)}
 if(d.zig){
  const x=detailsData.Devices[+d.zig],end=Date.now(),start=end-7*86400000
  let body=''
  for(const [key,label] of [['battery','Батарея, %'],['linkquality','LQI']]){
   const h=await request('/api/history?'+new URLSearchParams({id:'zigbee:'+x.Name+':'+key,from:start,to:end}))
   body+='<h3>'+label+'</h3>'+miniPlot(h.Points,start,end,'')
  }
  const logs=await request('/api/log?from='+start)
  popup(x.Name,body+logs.filter(l=>l.Device===x.Name).map(l=>record(full(l.At),l.Message)).join(''))
 }
 if(d.export!=null){const {Devices,Inventory,...safe}=detailsData;saveFile('LightHA.json',JSON.stringify(safe,null,2),'application/json')}
 if(d.wall!=null){document.body.classList.toggle('wall');switchTab(false);navigator.wakeLock?.request('screen').then(lock=>window.screenLock=lock).catch(()=>{})}
 if(b.id==='overview-tab'){document.body.classList.remove('wall');window.screenLock?.release()}
 }catch(err){b.disabled=false;notice('Не удалось выполнить · '+err.message);if(!extra.hidden)extra.innerHTML='<p class="problem">Ошибка загрузки</p>'}
})
if('serviceWorker' in navigator&&window.isSecureContext)navigator.serviceWorker.register('/sw.js').catch(()=>{})
