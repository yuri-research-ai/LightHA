// Configuration lives on disk. Only the persistent enable switch is editable.
const rulesTab = $('#rules-tab')
const rulePanel = $('#rules')
let rulesLoading=false, rulesDirty=false,checkTimer
function switchTab(rules){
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
 $('#nav').hidden=!state.Automations
 if(!state.Automations)switchTab(false)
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
  const {Rules,Timezone,Error,Dry}=await request('/api/automations')
  const date=new Intl.DateTimeFormat('ru',{timeZone:Timezone,day:'2-digit',month:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'})
  const fmtTime=t=>date.format(t)
  const open=new Set([...rulePanel.querySelectorAll('details[open]')].map(el=>el.dataset.id))
  const errors=Rules.filter(r=>r.Error).length
  $('#rules-summary').textContent=Rules.filter(r=>r.Enabled).length+' из '+Rules.length+' включено · '+Timezone+(Dry?' · Без отправки команд':'')+(errors?' · Ошибок: '+errors:'')
  $('#rules-error').textContent=Error
  $('#rule-list').innerHTML=Rules.map(r=>{
   const id=escapeText(r.ID),name=escapeText(r.Name||r.ID)
   const runs=r.Runs||[],last=runs[0],result=r.LastResult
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
   </dl>`:''}
   ${result?`<section class="check-result" aria-label="Результат последней проверки">
    ${checkDetails(result)}
   </section>`:''}
   ${last&&(!result||last.At>r.LastCheck||last.Failed&&last.At!==r.LastCheck)?`<p class="${last.Failed?'failure':'last'}">${fmtTime(last.At)} · ${escapeText(last.Message)}</p>`:''}
   <details data-id="${id}" ${open.has(r.ID)?'open':''}><summary>${id} · Журнал (${runs.length})</summary>
   ${runs.map(run=>`<div class="rule-entry"><small>${fmtTime(run.At)}</small>
    <div>${run.Result?checkDetails(run.Result):`<span class="${run.Failed?'failure':''}">${escapeText(run.Message)}</span>`}</div>
   </div>`).join('')}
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
 const button=e.target.closest('[data-rule]')
 if(!button||button.disabled)return
 button.disabled=true
 try{
  const response=await fetch('/api/automations',{method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify({ID:button.dataset.rule,Enabled:button.getAttribute('aria-checked')!=='true'})})
  if(!response.ok)throw Error(response.status)
 }catch{notice('Не удалось изменить состояние автоматизации')}
 finally{refreshRules()}
})
