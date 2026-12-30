let pinned=0,layers=[],layerKey='',logKey='',markers=[],compareAt=0
const enabledLayers=new Set()
function miniPlot(points,start,end,unit){
 return '<div class="extra-chart">'+plot([{points,tone:'var(--accent)'}],true,start,end).replaceAll('°',unit)+'</div>'
}
const chartPeriods={last24:24,last48:48,lastWeek:168}
function chartBar(){
 const options={'prev':'←',last24:tr('Last 24h','За 24 ч'),last48:tr('Last 48h','За 48 ч'),lastWeek:tr('Last week','За неделю'),'next':'→','layers':tr('Layers','Слои'),'pin':tr('Pin','Закрепить'),'compare':tr('Compare','Две точки'),'sets':tr('Sets','Наборы'),'csv':'CSV','screen':'⛶'}
 $('#chart-tools').innerHTML=Object.entries(options).map(([k,v])=>`<button data-chart="${k}" aria-label="${({prev:tr('Back','Назад'),next:tr('Forward','Вперёд'),screen:tr('Full screen','На весь экран')})[k]||v}">${v}</button>`).join('')
}
chartBar()
const layerNames={target:tr('Setpoints','Уставки'),humidity:tr('Humidity','Влажность'),power_w:tr('Power','Мощность'),previous:tr('Previous period','Предыдущий период'),events:tr('Commands & connectivity','Команды и связь')}
function drawLayers(chosen,start,end){
 for(const l of layers){
  if(l.key==='humidity'||l.key==='power_w'){
   const unit=l.key==='humidity'?'%':` ${tr('W','Вт')}`
   $('#layers').insertAdjacentHTML('beforeend','<div class="meta">'+esc(l.name)+' · '+layerNames[l.key]+unit+'</div>'+miniPlot(l.points,start,end,unit))
  }
 }
 if(enabledLayers.has('events')){
  markers.forEach((x,i)=>{
   if(x.At>=start&&x.At<=end&&(!x.Device||chosen.some(c=>c.ID===x.Device))){
    graph.insertAdjacentHTML('beforeend',`<button class="marker" style="left:${(x.At-start)*100/(end-start)}%" data-mark="${i}" title="${esc(x.Source+' · '+report(x.Message))}"></button>`)
   }
  })
 }
}
function chartExtras(chosen,start,end){
 for(const [key,duration] of Object.entries(chartPeriods)){
  document.querySelector('[data-chart="'+key+'"]').setAttribute('aria-pressed',!zoom&&!custom&&hours===duration)
 }
 const pinButton=document.querySelector('[data-chart="pin"]')
 pinButton.textContent=pinned?tr('Unpin','Открепить'):tr('Pin','Закрепить')
 pinButton.setAttribute('aria-label',pinButton.textContent)
 $('#layers').innerHTML=''
 const keys=[...enabledLayers].filter(k=>k!=='events')
 const tag=JSON.stringify([chosen.map(x=>x.ID),keys,version,Math.floor(to/60000)])
 if(tag!==layerKey){
  layerKey=tag;layers=[]
  const width=to-from
  if(keys.length)Promise.all(chosen.flatMap(c=>keys.map(async k=>{
   const prev=k==='previous',offset=prev?width:0
   const h=await request('/api/history?'+new URLSearchParams({id:c.ID+(prev?'':':'+k),from:from-offset,to:to-offset}))
   return {key:k,name:displayName(c.Name),tone:c.tone,points:h.Points.map(p=>[p[0]+offset,...p.slice(1)])}
  }))).then(data=>{if(layerKey===tag){layers=data.filter(x=>x.points.length);detail()}}).catch(()=>notice(tr('Layer history unavailable','История слоя недоступна')))
 }
 const key=version+'-'+Math.floor(to/15000)
 if(enabledLayers.has('events')&&logKey!==key){
  logKey=key
  request('/api/log?from='+from+'&to='+to).then(data=>{if(logKey===key){markers=data;detail()}}).catch(()=>notice(tr('No log','Нет журнала')))
 }
 const overlay=layers.filter(l=>['previous','target'].includes(l.key)).map(l=>({...l,points:visiblePoints(l.points,start,end)}))
 if(overlay.length){
  graph.innerHTML=plot([...chosen,...overlay],true,start,end)+'<div class="tip"><span></span></div>'
  graph.querySelectorAll('.series').forEach((el,i)=>{if(i>=chosen.filter(x=>x.points.length).length)el.setAttribute('stroke-dasharray','6 5')})
 }
 drawLayers(chosen,start,end)
 if(pinned&&pinned>=start&&pinned<=end){
  const tip=$('.tip');tip.style.cssText='display:block;left:'+100*(pinned-start)/(end-start)+'%'
  tip.firstChild.hidden=true
  $('.cursor-time').textContent=full(pinned)
  for(const d of chosen)document.querySelector('[data-series="'+d.ID+'"] b').textContent=fmt(nearest(d.points,pinned)?.[1])
 }
}
let cursor=0
graph.addEventListener('pointermove',ev=>{
 const [a,b]=windowRange()
 cursor=Math.round(a+fraction(ev.clientX)*(b-a))
})
graph.addEventListener('dblclick',()=>{pinned=0;scaleBy(0,.5)})
document.addEventListener('click',ev=>{
 const b=ev.target.closest('button')
 if(!b)return
 const d=b.dataset,[a,z]=windowRange(),width=z-a
 if(d.mark!=null){
  const x=markers[+d.mark]
  popup(x.Source,record(full(x.At),report(x.Message)))
 }
 if(d.layer){
  if(enabledLayers.has(d.layer))enabledLayers.delete(d.layer);else enabledLayers.add(d.layer)
  b.setAttribute('aria-pressed',String(enabledLayers.has(d.layer)));detail()
 }
 if(d.applySet){showSeries(JSON.parse(localStorage.getItem('savedCharts'))[d.applySet].filter(id=>card(id)));sheet.close()}
 if(!d.chart)return
 if(Object.hasOwn(chartPeriods,d.chart)){changePeriod(chartPeriods[d.chart],null);return}
 switch(d.chart){
 case 'prev':if(a>width)changePeriod(null,[a-width,a]);break
 case 'next':{const t=Math.min(z+width,Date.now());changePeriod(null,[t-width,t]);break}
 case 'screen':if(document.fullscreenElement)document.exitFullscreen();else $('#history').requestFullscreen?.();break
 case 'layers':popup(tr('Chart layers','Слои графика'),'<div class="tools">'+Object.entries(layerNames).map(([k,v])=>`<button data-layer="${k}" aria-pressed="${enabledLayers.has(k)}">${v}</button>`).join('')+`</div><small>${tr('Dashed lines show the previous period or setpoint. Humidity and power appear below when available','Пунктир — предыдущий период или уставка. Влажность и мощность выводятся ниже, если есть показания')}.</small>`);break
 case 'pin':pinned=pinned?0:cursor||z;detail();break
 case 'compare':{
  if(!compareAt){compareAt=cursor||a;notice(tr('Move the cursor and press “Compare” again','Переместите курсор и нажмите «Две точки» ещё раз'));break}
  const end=cursor||z
  popup(tr('Temperature difference','Разница температур'),'<p class="meta">'+full(compareAt)+' → '+full(end)+'</p>'+[...selected].map(id=>{
   const pts=historyData[id].Points,p=nearest(pts,compareAt),q=nearest(pts,end)
   return record(displayName(card(id).Name),p&&q?num(q[1]-p[1])+' °C':'—')
  }).join(''));compareAt=0;break
 }
 case 'sets':{
  const saved=JSON.parse(localStorage.getItem('savedCharts')||'{}')
  popup(tr('Sensor sets','Наборы датчиков'),'<div class="tools">'+Object.keys(saved).map(name=>`<button data-apply-set="${esc(name)}">${esc(name)}</button>`).join('')+`<button id="save-set">${tr('Save current selection','Сохранить текущий')}</button></div>`)
  $('#save-set').onclick=()=>{const name=prompt(tr('Set name','Имя набора'));if(name)localStorage.setItem('savedCharts',JSON.stringify({...saved,[name]:[...selected]}));sheet.close()}
  break
 }
 case 'csv':{
  const rows=['id,time,temperature,min,max,count']
  for(const id of selected)for(const p of historyData[id].Points)if(p[0]>=a&&p[0]<=z)rows.push([id,new Date(p[0]).toISOString(),p[1],p[3]??p[1],p[4]??p[1],p[5]??1].join(','))
  saveFile('LightHA.csv',rows.join('\r\n'),'text/csv');break
 }
 }
})
