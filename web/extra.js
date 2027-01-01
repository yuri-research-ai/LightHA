const sheet=$('#sheet'),extra=$('#extra'),esc=escapeText
const num=v=>v==null?'—':Number(v).toLocaleString(locale,{maximumFractionDigits:2})
const bytes=v=>num(v/1048576)+` ${tr('MiB','МиБ')}`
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
 $('#theme').title=`${tr('Theme','Тема')} · `+({auto:tr('system','как в системе'),dark:tr('dark','тёмная'),light:tr('light','светлая')})[mode]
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
 const heating=isHeating(c)?'<b class="trend">'+(cached?tr('Heating · cached','Нагрев · кэш'):tr('Heating','Нагрев'))+'</b>':''
 const hold=state.Overrides?.[c.ID]
 return `<div class="meta">${ps.length?`24 ${tr('h','ч')} · `+fmt(min)+' – '+fmt(max):tr('No history','Нет истории')}${trend!=null?'<span class="trend">'+(trend>0?'↑ ':trend<0?'↓ ':'→ ')+fmt(Math.abs(trend))+`/${tr('h','ч')}</span>`:''}${heating}
 ${hold?.Until>now?`<br>${tr('Manual','Вручную')} · `+(hold.Until>now+864000000?tr('until cancelled','до отмены'):full(hold.Until)):''}
 ${hold?.Stop?`<br>${tr('Switch off','Отключение')} · `+full(hold.Stop):''}</div>`
}
function rooms(){
 const names=[...new Set(state.Cards.map(c=>c.Room).filter(Boolean))]
 if(!names.includes(room))room=''
 $('#room-list').innerHTML=names.length?['',...names].map(x=>`<button data-room="${esc(x)}" aria-pressed="${x===room}">${esc(x||tr('All rooms','Все комнаты'))}</button>`).join(''):''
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
 let html=state.Writable?`<h3>${tr('Manual control','Ручное управление')}</h3><div class="meta">${tr('Pause regular rules. Protective shutoffs stay active','Приостановить обычные правила. Защитные отключения останутся активны')}.</div><div class="tools">
 ${[30,60,120].map(m=>option(id,'hold',m+` ${tr('min','мин')}`,m)).join('')}${state.Automations?option(id,'next',tr('Until next schedule','До расписания')):''}${option(id,'tomorrow',tr('Until tomorrow','До завтра'))}${option(id,'indefinite',tr('Until cancelled','До отмены'))}${option(id,'resume',tr('Clear pause and timer','Снять паузу и таймер'))}</div>`:`<small>${tr('Read only','Только чтение')}</small>`
 if(c.Icon!=='boiler'){popup(displayName(c.Name),html);return}
 const [data,rules]=await Promise.all([request('/api/analysis?id='+id+'&rate='+rate+'&target='+target),state.Automations?request('/api/automations'):null])
 target=data.Target
 const plans=rules?.Rules.filter(r=>r.Device===id&&r.Valid&&r.Heating)||[]
 const e=data.Energy,cycles=e.Cycles||[],last=cycles.filter(x=>x.Complete).at(-1)
 const eta=c.Value==null||Date.now()-c.Updated>1800000?null:Math.ceil(rate?Math.max(0,target-c.Value)*rate:data.Estimate)
 const plan=plans.find(r=>r.Enabled)
 html=stats([[`${tr('To','До')} `+target+' °C',eta==null?'—':eta+` ${tr('min','мин')}`],[tr('If started now','При старте сейчас'),eta==null?'—':new Date(Date.now()+eta*60000).toLocaleTimeString(locale,{timeStyle:'short'})],[tr('Rate','Коэффициент'),data.Model],[tr('Hourly change','Изменение за час'),data.Cooling==null?'—':num(-data.Cooling)+' °C']])+
 `<div class="meta">${data.N>=3?`${tr('Median','Медиана')} · `+data.N+` ${tr('cycles','циклов')}`:tr('Too few cycles · using fallback rate','Мало циклов · резервный коэффициент')}${plan?.Planned?` · ${tr('Start','Включение')} `+full(plan.Planned)+` ${tr('in','через')} `+Math.max(0,Math.ceil((plan.Planned-Date.now())/60000))+` ${tr('min','мин')}`:''}</div>
 ${state.Writable&&c.CanPower?`<div class="tools"><button data-now="${id}" ${c.Enabled?'disabled':''}>${tr('Heat now','Нагреть сейчас')}</button>${[30,60,90].map(m=>option(id,'timer',`${tr('For','На')} `+m+` ${tr('min','мин')}`,m)).join('')}</div><small>${tr('Timer requires','Таймер зависит от доступности')} LightHA ${tr('and network access. Check the relay if there is no confirmation','и сети. При отсутствии подтверждения проверьте реле')}.</small>`:''}
 ${plans.map(r=>`<h3>${esc(displayName(r.Name))}</h3><div class="tools">${option(r.ID,'today',tr('Skip today','Пропустить сегодня'))}${option(r.ID,'target',`${tr('Today’s target','Цель на сегодня')}…`)}</div>`).join('')}`+html+
 `${(data.Bands||[]).map(b=>record(b.Low+'–'+b.High+` °C · ${tr('cycles','циклов')} `+b.Count,num(b.Rate)+` ${tr('min','мин')}/°C`)).join('')}<h3>${tr('30-day simulation','Расчёт на истории · 30 дней')}</h3><p class="meta">${tr('Estimate based on the temperature at calculation time. The heating model estimates the risk of missing the target and excludes changes in water use','Оценка для температуры на момент расчёта. Риск опоздания рассчитан по модели нагрева. Изменения расхода воды не учтены')}.</p>
 <form id="simulation" class="tools" data-id="${id}"><label>${tr('min','мин')}/°C <input id="rate" type="number" step=".01" min="1" max="30" value="${(rate||data.Rate).toFixed(2)}"></label><label>${tr('Target','Цель')} °C <input id="goal" type="number" min="10" max="90" value="${target}"></label><button>${tr('Compare','Сравнить')}</button></form>
 <details><summary>${tr('Forecast for','Прогноз к')} ${data.Ready} · ${tr('days at risk','дней с риском')} ${(data.Simulation||[]).filter(d=>d.Late).length}</summary>
 ${(data.Simulation||[]).reverse().map(d=>record(d.Day+' · '+fmt(d.Temperature),d.Start+' · '+num(d.Minutes)+` ${tr('min','мин')} · YAML `+num(d.BaseMinutes)+` ${tr('min','мин')}`+(d.Late?` · ${tr('at risk','риск')}`:''))).join('')}</details>
 <details><summary>${tr('Cycles','Циклы')} · ${cycles.length}${last?` · ${tr('latest','последний')} `+num((last.End-last.Start)/60000)+` ${tr('min','мин')}`:''}</summary>
 ${cycles.reverse().map(x=>record(full(x.Start)+' · '+num((x.End-x.Start)/60000)+` ${tr('min','мин')}`,num(x.KWh)+` ${tr('kWh','кВт·ч')}`+(state.Tariff?' · '+num(x.Cost)+' ₽':'')+(x.Usable?' · '+num(x.Rate)+` ${tr('min','мин')}/°C`:''))).join('')}</details>`
 popup(displayName(c.Name),html)
 $('#simulation').onsubmit=ev=>{ev.preventDefault();deviceMenu(c,+$('#rate').value,+$('#goal').value).catch(()=>notice(tr('Calculation failed','Ошибка расчёта')))}
}
function interval(which){
 const now=Date.now(),d=new Date(now);d.setHours(0,0,0,0)
 if(which==='yesterday'){const end=+d;d.setDate(d.getDate()-1);return [+d,end]}
 if(which==='month'||which==='previous'){d.setDate(1);if(which==='previous'){const end=+d;d.setMonth(d.getMonth()-1);return [+d,end]}}
 return [+d,now]
}
async function energyView(){
 let [start,end]=energyPeriod==='custom'?windowRange():interval(energyPeriod)
 const controls='<div class="tools">'+Object.entries({today:tr('Today','Сегодня'),yesterday:tr('Yesterday','Вчера'),month:tr('This month','Месяц'),previous:tr('Last month','Прошлый месяц'),custom:tr('Chart range','Период с графика')}).map(([v,k])=>`<button data-energy="${v}" aria-pressed="${v===energyPeriod}">${k}</button>`).join('')+'</div>'
 if(end-start>93*86400000)return controls+tr('Select up to 93 days on the chart','Выберите на графике период до 93 дней')
 const items=await request('/api/analysis?from='+start+'&to='+end)
 const sum=k=>items.reduce((x,y)=>x+y[k],0)
 return controls+`<p class="meta">${full(start)} — ${full(end)} · ${tr('cost at home tariffs','стоимость по тарифам дома')}</p>`+
 stats([[tr('Consumption','Расход'),num(sum('KWh'))+` ${tr('kWh','кВт·ч')}`],[tr('Cost','Стоимость'),state.Tariff?num(sum('Cost'))+' ₽':tr('No tariff','Нет тарифа')],[tr('Starts','Включения'),items.reduce((s,x)=>s+(x.Cycles?.length||0),0)]])+
 items.map(x=>`<div class="surface">${record(displayName(x.Name),num(x.Hours)+` ${tr('h','ч')} · `+(x.Estimated&&!card(x.ID)?.RatedWatts?tr('power rating missing','мощность не задана'):num(x.KWh)+` ${tr('kWh','кВт·ч')}`+(state.Tariff?' · '+num(x.Cost)+' ₽':'')))}<small>${x.Estimated?tr('Estimated from rated power','Оценка по паспортной мощности'):`${tr('Power readings · coverage','Показания мощности · покрытие')} `+num(x.Coverage*100)+'%'} · ${tr('cycles','циклов')} ${x.Cycles?.length||0} · ${tr('short heating cycles','короткие догревы')} ${num(x.Maintenance)} ${tr('kWh','кВт·ч')}</small></div>`).join('')
}
async function showView(name){
 view=name;switchTab(false);$('#overview').hidden=true;extra.hidden=false
 document.querySelectorAll('#nav button').forEach(b=>b.setAttribute('aria-pressed',String(b.dataset.view===name)))
 const title={system:tr('System','Система'),energy:tr('Energy','Энергия'),devices:tr('Devices','Устройства')}[name]
 extra.innerHTML='<h1>'+title+`</h1><p class="meta">${tr('Loading','Загрузка')}…</p>`
 let body=''
 if(name==='energy')body=await energyView()
 else{
 const s=await request('/api/system')
 if(view!==name)return
 detailsData=s
 if(name==='devices'){
 body='<p class="meta">Zigbee2MQTT · '+s.Devices.length+` ${tr('devices','устройств')}</p>`+s.Devices.map((d,i)=>`<div class="surface"><div class="row"><h2>${esc(d.Name)}</h2><small>${d.Available===false?tr('Unavailable','Недоступно'):d.Last?esc(age(d.Last)):tr('No data','Нет данных')}</small></div>
 <p class="meta">${esc([d.Vendor,d.Model,d.IEEE].filter(Boolean).join(' · '))} · ${esc(d.Cards?.join(', ')||tr('Unconfigured','Нет в конфиге'))}</p>
 ${record(`${tr('Battery','Батарея')} · LQI`,num(d.Battery)+'% · '+num(d.LQI))}
 ${record(tr('Messages per minute','Сообщений в минуту'),num(d.Count*60000/(Date.now()-s.Started)))}
 <div class="tools"><button data-zig="${i}">${tr('Connection history','История связи')}</button></div>
 <details><summary>${tr('Latest readings and properties','Последние данные и свойства')}</summary>${jsonBlock(d.Payload)}${jsonBlock(s.Inventory[i].Definition)}</details></div>`).join('')
 }else{
 const logs=await request('/api/log')
 body=`<div class="tools"><button data-export>${tr('Export diagnostics','Экспорт диагностики')}</button><button data-wall>${tr('Wall mode','Настенный режим')}</button><button data-view="system">${tr('Refresh','Обновить')}</button></div>`+
 Object.values(s.Alerts||{}).map(v=>'<p class="problem">'+esc(v)+'</p>').join('')+
 stats([['MQTT',s.MQTT?tr('Online','В сети'):tr('Disconnected','Отключён')],['Zigbee2MQTT',s.Bridge?tr('Online','В сети'):tr('Disconnected','Отключён')],[`${tr('Memory','Память')} Go`,bytes(s.Memory)],[tr('Free space','Свободно'),bytes(s.Free)],[tr('Throughput','Поток'),num(s.Messages*60000/(Date.now()-s.Started))+` / ${tr('min','мин')}`],[tr('Started','Запуск'),stamp(s.Started)]])+
 '<div class="surface">'+[[tr('Version','Версия'),s.Version+' · '+(s.Commit||`${tr('no','без')} SHA`)+' · '+s.Go],[tr('New readings in 24 h','Новых показаний за сутки'),num(s.SamplesDay)],[tr('Database growth since startup','Рост базы с запуска'),bytes(s.Growth)],[tr('Readings','Показания'),num(s['count(*)'])+` · ${tr('aggregates','агрегатов')} `+num(s.Buckets)],[tr('First · last','Первое · последнее'),stamp(s['min(t)'])+' — '+stamp(s['max(t)'])],...Object.keys(s).filter(k=>k.endsWith('.db')).map(k=>[k,bytes(s[k])+' · WAL '+bytes(s[k+'-wal'])]),[tr('Aggregation','Агрегация'),stamp(s.Compact)],[tr('Log cleanup','Очистка журнала'),stamp(s.Prune)],['SQLite',s.Integrity||tr('Check pending','Проверка ожидается')],[tr('Backup','Резервная копия'),s.Backup||'—'],[tr('Configuration','Конфигурация'),s.ConfigError||'OK']].map(x=>record(...x)).join('')+
 `<details><summary>${tr('Effective configuration','Эффективная конфигурация')}</summary>`+jsonBlock(state.Cards)+`</details></div><h2>${tr('Commands and events','Команды и события')}</h2><div class="surface">`+logs.map(x=>record(full(x.At)+' · '+x.Source+' · '+x.Device,report(x.Message))).join('')+'</div>'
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
  const t=d.op==='target'?Number(prompt(`${tr('Today’s target','Цель на сегодня')}, °C`,'50')):0
  if(d.op==='target'&&!t)return
  b.disabled=true;await manage(d.manage,d.op,+d.min,t)
 }
 if(d.preview){
  const data=await manage(d.preview,'preview')
  const r=(await request('/api/automations')).Rules.find(x=>x.ID===d.preview)
  popup(tr('Preview without sending','Проверка без отправки'),(data.Results||[data.Result]).map(checkDetails).join('<hr>')+(r.Thermostat||r.SolarGuard?'':'<div class="tools"><button data-replay="'+esc(r.ID)+`">${tr('Replay last 7 days','На истории за 7 дней')}</button></div><div id="replayed"></div>`)+`<p class="meta">${tr('Active','Действующий')} YAML · `+stamp(r.Loaded)+' · '+esc(r.Revision)+'</p><pre>'+esc(data.YAML)+'</pre>')
 }
 if(d.replay){
  b.disabled=true
  const x=await request('/api/replay?'+new URLSearchParams({id:d.replay,days:7}))
  $('#replayed').innerHTML=stats([[tr('Checks','Проверки'),x.Checks],[tr('Runs','Запуски'),x.Fires],[tr('No data','Нет данных'),x.Missing]])+`<p class="meta">${tr('Based on recorded states. No commands are sent and their effects are not simulated. Up to 50 examples','По записанным состояниям, без отправки команд и моделирования их последствий. До 50 примеров')}.</p>`+(x.Examples||[]).map(l=>record(full(l.At),report(l.Message))).join('')
 }
 const jump=b.closest('[data-jump]')
 if(jump){const t=+jump.dataset.jump;switchTab(false);changePeriod(null,[t-3600000,Math.min(Date.now(),t+3600000)]);if(card(jump.dataset.device))choose(jump.dataset.device)}
 if(d.zig){
  const x=detailsData.Devices[+d.zig],end=Date.now(),start=end-7*86400000
  let body=''
  for(const [key,label] of [['battery',`${tr('Battery','Батарея')}, %`],['linkquality','LQI']]){
   const h=await request('/api/history?'+new URLSearchParams({id:'zigbee:'+x.Name+':'+key,from:start,to:end}))
   body+='<h3>'+label+'</h3>'+miniPlot(h.Points,start,end,'')
  }
  const logs=await request('/api/log?from='+start)
  popup(x.Name,body+logs.filter(l=>l.Device===x.Name).map(l=>record(full(l.At),report(l.Message))).join(''))
 }
 if(d.export!=null){const {Devices,Inventory,...safe}=detailsData;saveFile('LightHA.json',JSON.stringify(safe,null,2),'application/json')}
 if(d.wall!=null){document.body.classList.toggle('wall');switchTab(false);navigator.wakeLock?.request('screen').then(lock=>window.screenLock=lock).catch(()=>{})}
 if(b.id==='overview-tab'){document.body.classList.remove('wall');window.screenLock?.release()}
 }catch(err){b.disabled=false;notice(`${tr('Could not run','Не удалось выполнить')} · `+err.message);if(!extra.hidden)extra.innerHTML=`<p class="problem">${tr('Loading failed','Ошибка загрузки')}</p>`}
})
if('serviceWorker' in navigator&&window.isSecureContext)navigator.serviceWorker.register('/sw.js').catch(()=>{})
