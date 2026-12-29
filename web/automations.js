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
 return `<strong class="${result.Failed?'failure':''}">${escapeText(result.Outcome)}</strong>
  <div>${escapeText(result.Reason)}</div>
  <div class="check-readings">${result.Readings.map(value=>`<span>${escapeText(value)}</span>`).join('')}</div>`
}
async function refreshRules(){
 if(rulesLoading){rulesDirty=true;return}
 rulesLoading=true
 try{
  const {Rules,Timezone,Error,Dry,JournalSince}=await request('/api/automations')
  const date=new Intl.DateTimeFormat('ru',{timeZone:Timezone,day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'})
  const fmtTime=t=>date.format(t)
  const open=new Set([...rulePanel.querySelectorAll('details[open]')].map(el=>el.dataset.id))
  for(const key of journalPages.keys()){
   if(!open.has(key)||!Rules.some(r=>r.ID===key))journalPages.delete(key)
  }
  const errors=Rules.filter(r=>r.Error).length
  $('#rules-summary').textContent=Rules.filter(r=>r.Enabled).length+' из '+Rules.length+' включено · '+Timezone+(Dry?' · Без отправки команд':'')+(errors?' · Ошибок: '+errors:'')
  $('#rules-error').textContent=Error
  $('#rule-list').innerHTML=Rules.map(r=>{
   const id=escapeText(r.ID),name=escapeText(r.Name||r.ID)
   const last=r.Runs?.[0],result=r.LastResult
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
   const status=!r.Enabled?'Выключена':r.Planned>Date.now()?'Включение запланировано на '+fmtTime(r.Planned):r.Status||'Ожидание'
   return `<article class="rule ${r.Error?'invalid':r.Enabled?'active':''}">
   <div class="row"><h2>${name}</h2>
   <button class="power" role="switch" aria-label="${name}" data-rule="${id}" aria-checked="${r.Enabled}" ${r.Valid?'':'disabled'}><span>${r.Enabled?'Вкл':'Выкл'}</span><i></i></button></div>
   ${r.Error?`<p class="problem">${id} · ${escapeText(r.Error)}${r.Valid?'<br>Используется последняя рабочая версия.':'<br>Нет рабочей версии.'}</p>`:''}
   ${r.Valid?`<div class="when">${escapeText(r.Schedule)}${r.Dry?' · Симуляция':''}</div>
   <p>${escapeText(r.Action)}</p>
   ${!result||!r.Enabled||r.Planned>Date.now()||r.Status==='Нет связи с MQTT'? `<div class="rule-state">${escapeText(status)}</div>`:''}
   <dl class="checks">
    <div><dt>Последняя проверка</dt><dd class="last-check">${r.LastCheck?fmtTime(r.LastCheck):'Ещё не было'}</dd></div>
    <div><dt>Следующая проверка</dt><dd class="next-check">${r.NextCheck?fmtTime(r.NextCheck):'—'}</dd></div>
   </dl>
   <div class="meta">Сегодня · ${r.Count} запусков ${r.LastSuccess?(r.Thermostat?' · Отправлено ':' · Подтверждено ')+fmtTime(r.LastSuccess):''} ${r.NextCheck?' · Через '+Math.max(1,Math.ceil((r.NextCheck-Date.now())/60000))+' мин':''}</div>
   <div class="tools"><button data-preview="${id}">Проверить · YAML</button><button data-manage="${id}" data-op="pause" data-min="${r.Pause>Date.now()?0:60}">${r.Pause>Date.now()?'Возобновить · '+fmtTime(r.Pause):'Пауза 1 ч'}</button><button data-manage="${id}" data-op="skip">${r.Skip?'Отменить пропуск':'Пропустить запуск'}</button></div>
   ${r.Conflict?'<p class="problem">'+escapeText(r.Conflict)+'</p>':''}`:''}
   ${result?`<section class="check-result" aria-label="Результат последней проверки">
    ${checkDetails(result)}
   </section>`:''}
   ${last&&(!result||last.At>r.LastCheck||last.Failed&&last.At!==r.LastCheck)?`<p class="${last.Failed?'failure':'last'}">${fmtTime(last.At)} · ${escapeText(last.Message)}</p>`:''}
   <details data-id="${id}" ${open.has(r.ID)?'open':''}><summary>${id} · Журнал за 7 дней (${runs.length}${page.more?'+':''})</summary>
   ${page.pinned?'<button class="journal-action" data-latest>К последним записям</button>':''}
   ${runs.map(run=>`<div class="rule-entry" data-jump="${run.At}" data-device="${escapeText(r.Device)}" title="Открыть на графике"><small><button>${fmtTime(run.At)}</button></small>
    <div>${run.Result?checkDetails(run.Result):`<span class="${run.Failed?'failure':''}">${escapeText(run.Message)}</span>`}</div>
   </div>`).join('')}
   ${page.more?`<button class="journal-action" data-more ${page.loading?'disabled':''}>${page.loading?'Загрузка…':'Показать ещё'}</button>`:''}
   </details></article>`
  }).join('')||'<p class="empty">В каталоге автоматизаций нет файлов .yaml</p>'
  clearTimeout(checkTimer)
  const next=Math.min(...Rules.filter(r=>r.NextCheck).map(r=>r.NextCheck))
  if(!rulePanel.hidden&&Number.isFinite(next)){
   checkTimer=setTimeout(refreshRules,Math.max(1000,next-Date.now()+250))
  }
 }catch{
  $('#rules-error').textContent='Не удалось обновить автоматизации'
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
  action.textContent='Загрузка…'
  try{
   const query=new URLSearchParams({id,before:page.runs.at(-1).Seq})
   const {Runs,HasMore}=await request('/api/automations/journal?'+query)
   page.runs.push(...Runs)
   page.more=HasMore
  }catch{notice('Не удалось загрузить журнал')}
  finally{page.loading=false;refreshRules()}
  return
 }
 const button=e.target.closest('[data-rule]')
 if(!button||button.disabled)return
 button.disabled=true
 try{
  const response=await fetch('/api/automations',{method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify({ID:button.dataset.rule,Enabled:button.getAttribute('aria-checked')!=='true'})})
  if(!response.ok)throw Error(response.status)
 }catch{notice('Не удалось изменить состояние автоматизации')}
 finally{refreshRules()}
})

$('#outcome').onchange=$('#journal-date').onchange=refreshRules
