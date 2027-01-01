// Configuration lives on disk. Only the persistent enable switch is editable.
const rulesTab = $('#rules-tab')
const rulePanel = $('#rules')
const journalPages=new Map()
let rulesLoading=false, rulesDirty=false,checkTimer
function switchTab(rules){
 $('#extra').hidden=true
 document.querySelectorAll('[data-view]').forEach(b=>b.setAttribute('aria-pressed','false'))
 $('#overview').hidden=rules
 rulePanel.hidden=!rules
 rulesTab.setAttribute('aria-pressed',String(rules))
 $('#overview-tab').setAttribute('aria-pressed',String(!rules))
 if(rules)refreshRules()
 else clearTimeout(checkTimer)
}
rulesTab.onclick=()=>switchTab(true)
$('#overview-tab').onclick=()=>switchTab(false)
function updateTabs(){
 $('#nav').hidden=false;rulesTab.hidden=!state.Automations
 if(!state.Automations&&!rulePanel.hidden)switchTab(false)
 else if(!rulePanel.hidden)refreshRules()
}
function checkDetails(result){
 return `<strong class="${result.Failed?'failure':''}">${escapeText(report(result.Outcome))}</strong>
  <div>${escapeText(report(result.Reason))}</div>
  <div class="check-readings">${result.Readings.map(value=>`<span>${escapeText(report(value))}</span>`).join('')}</div>`
}
async function refreshRules(){
 if(rulesLoading){rulesDirty=true;return}
 rulesLoading=true
 try{
  const {Rules,Timezone,Error,Dry,JournalSince}=await request('/api/automations')
  const date=new Intl.DateTimeFormat(locale,{timeZone:Timezone,day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'})
  const fmtTime=t=>date.format(t)
  const open=new Set([...rulePanel.querySelectorAll('details[open]')].map(el=>el.dataset.id))
  for(const key of journalPages.keys()){
   if(!open.has(key)||!Rules.some(r=>r.ID===key))journalPages.delete(key)
  }
  const errors=Rules.filter(r=>r.Error).length
  $('#rules-summary').textContent=Rules.filter(r=>r.Enabled).length+` ${tr('of','из')} `+Rules.length+` ${tr('enabled','включено')} · `+Timezone+(Dry?` · ${tr('Dry run','Без отправки команд')}`:'')+(errors?` · ${tr('Errors','Ошибок')}: `+errors:'')
  $('#rules-error').textContent=report(Error)
  $('#rule-list').innerHTML=Rules.map(r=>{
   const id=escapeText(r.ID),name=escapeText(displayName(r.Name)||r.ID)
   const last=r.Runs?.[0],result=r.LastResult
   const checks=r.Thermostat?r.Runs?.filter(run=>run.At===r.LastCheck&&run.Result).reverse():null
   let page=journalPages.get(r.ID)
   if(page?.pinned)page.runs=page.runs.filter(run=>run.At>=JournalSince)
   if(!page?.pinned||!page.runs.length){
    page={runs:r.Runs||[],more:r.HasMore}
    journalPages.set(r.ID,page)
   }
   const runs=page.runs.filter(run=>{
 const type=run.Failed?'error':/подтверждено|программа подтверждена|отправлена в MQTT|Симуляция/.test(run.Message)?'yes':'no'
 const day=new Intl.DateTimeFormat('sv-SE',{timeZone:Timezone}).format(run.At)
 return (!$('#outcome').value||$('#outcome').value===type)&&(!$('#journal-date').value||$('#journal-date').value===day)
 })
   const status=!r.Enabled?tr('Disabled','Выключена'):r.Planned>Date.now()?`${tr('Scheduled to start at','Включение запланировано на')} `+fmtTime(r.Planned):r.Status||tr('Waiting','Ожидание')
   return `<article class="rule ${r.Error?'invalid':r.Enabled?'active':''}">
   <div class="row"><h2>${name}</h2>
   <button class="power" role="switch" aria-label="${name}" data-rule="${id}" aria-checked="${r.Enabled}" ${r.Valid?'':'disabled'}><span>${r.Enabled?tr('On','Вкл'):tr('Off','Выкл')}</span><i></i></button></div>
   ${r.Error?`<p class="problem">${id} · ${escapeText(report(r.Error))}${r.Valid?`<br>${tr('Using the last valid version','Используется последняя рабочая версия')}.`:`<br>${tr('No valid version','Нет рабочей версии')}.`}</p>`:''}
   ${r.Valid?`<div class="when">${escapeText(report(r.Schedule))}${r.Dry?` · ${tr('Simulation','Симуляция')}`:''}</div>
   <p>${escapeText(report(r.Action))}</p>
   ${r.SolarGuard?'<small>Sun data by <a href="https://sunrise-sunset.org/" target="_blank" rel="noopener noreferrer">Sunrise-Sunset.org</a></small>':''}
   ${!result||!r.Enabled||r.Planned>Date.now()||r.Status==='Нет связи с MQTT'? `<div class="rule-state">${escapeText(report(status))}</div>`:''}
   <dl class="checks">
    <div><dt>${tr('Last check','Последняя проверка')}</dt><dd class="last-check">${r.LastCheck?fmtTime(r.LastCheck):tr('Never','Ещё не было')}</dd></div>
    <div><dt>${tr('Next check','Следующая проверка')}</dt><dd class="next-check">${r.NextCheck?fmtTime(r.NextCheck):'—'}</dd></div>
   </dl>
   <div class="meta">${tr('Today','Сегодня')} · ${r.Count} ${tr('runs','запусков')} ${r.LastSuccess?(r.Thermostat?` · ${tr('Sent','Отправлено')} `:` · ${tr('Confirmed','Подтверждено')} `)+fmtTime(r.LastSuccess):''} ${r.NextCheck?` · ${tr('In','Через')} `+Math.max(1,Math.ceil((r.NextCheck-Date.now())/60000))+` ${tr('min','мин')}`:''}</div>
   <div class="tools"><button data-preview="${id}">${tr('Preview','Проверить')} · YAML</button><button data-manage="${id}" data-op="pause" data-min="${r.Pause>Date.now()?0:60}">${r.Pause>Date.now()?`${tr('Resume','Возобновить')} · `+fmtTime(r.Pause):tr('Pause 1 h','Пауза 1 ч')}</button><button data-manage="${id}" data-op="skip">${r.Skip?tr('Cancel skip','Отменить пропуск'):tr('Skip next run','Пропустить запуск')}</button></div>
   ${r.Conflict?'<p class="problem">'+escapeText(report(r.Conflict))+'</p>':''}`:''}
   ${result?`<section class="check-result" aria-label="${tr('Last check result','Результат последней проверки')}">
    ${checks?.length?checks.map(run=>checkDetails(run.Result)).join('<hr>'):checkDetails(result)}
   </section>`:''}
   ${last&&(!result||last.At>r.LastCheck||last.Failed&&last.At!==r.LastCheck)?`<p class="${last.Failed?'failure':'last'}">${fmtTime(last.At)} · ${escapeText(report(last.Message))}</p>`:''}
   <details data-id="${id}" ${open.has(r.ID)?'open':''}><summary>${id} · ${tr('7-day log','Журнал за 7 дней')} (${runs.length}${page.more?'+':''})</summary>
   ${page.pinned?`<button class="journal-action" data-latest>${tr('Latest entries','К последним записям')}</button>`:''}
   ${runs.map(run=>`<div class="rule-entry" data-jump="${run.At}" data-device="${escapeText(run.Device||r.Device)}" title="${tr('Open in chart','Открыть на графике')}"><small><button>${fmtTime(run.At)}</button></small>
    <div>${run.Result?checkDetails(run.Result):`<span class="${run.Failed?'failure':''}">${escapeText(report(run.Message))}</span>`}</div>
   </div>`).join('')}
   ${page.more?`<button class="journal-action" data-more ${page.loading?'disabled':''}>${page.loading?`${tr('Loading','Загрузка')}…`:tr('Load more','Показать ещё')}</button>`:''}
   </details></article>`
  }).join('')||`<p class="empty">${tr('No automation files in this directory with extension','В каталоге автоматизаций нет файлов')} .yaml</p>`
  clearTimeout(checkTimer)
  const next=Math.min(...Rules.filter(r=>r.NextCheck).map(r=>r.NextCheck))
  if(!rulePanel.hidden&&Number.isFinite(next)){
   checkTimer=setTimeout(refreshRules,Math.max(1000,next-Date.now()+250))
  }
 }catch{
  $('#rules-error').textContent=tr('Could not refresh automations','Не удалось обновить автоматизации')
 }finally{
  rulesLoading=false
  if(rulesDirty){rulesDirty=false;refreshRules()}
 }
}
rulePanel.addEventListener('click',async e=>{
 const action=e.target.closest('[data-more],[data-latest]')
 if(action){
  const details=action.closest('details'),id=details.dataset.id
  const page=journalPages.get(id)
  if(action.hasAttribute('data-latest')){
   journalPages.delete(id)
   details.scrollIntoView({block:'start'})
   return refreshRules()
  }
  if(!page?.more||page.loading)return
  page.pinned=page.loading=true
  action.disabled=true
  action.textContent=`${tr('Loading','Загрузка')}…`
  try{
   const query=new URLSearchParams({id,before:page.runs.at(-1).Seq})
   const {Runs,HasMore}=await request('/api/automations/journal?'+query)
   page.runs.push(...Runs)
   page.more=HasMore
  }catch{notice(tr('Could not load the log','Не удалось загрузить журнал'))}
  finally{page.loading=false;refreshRules()}
  return
 }
 const button=e.target.closest('[data-rule]')
 if(!button||button.disabled)return
 button.disabled=true
 try{
  const response=await fetch('/api/automations',{method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify({ID:button.dataset.rule,Enabled:button.getAttribute('aria-checked')!=='true'})})
  if(!response.ok)throw Error(response.status)
 }catch{notice(tr('Could not update the automation','Не удалось изменить состояние автоматизации'))}
 finally{refreshRules()}
})

$('#outcome').onchange=$('#journal-date').onchange=refreshRules
