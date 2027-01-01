// Requires the two images built by docker compose -f compose.demo.yaml up --build.
import {execFileSync} from 'node:child_process'
import fs from 'node:fs'
import assert from 'node:assert/strict'
import {setTimeout as wait} from 'node:timers/promises'

fs.mkdirSync('.tmp',{recursive:true})
const dir=fs.mkdtempSync('.tmp/automation-')
const project='lha-auto-'+Date.now()
const docker=(...args)=>execFileSync('docker',['compose','-p',project,'-f','compose.demo.yaml','-f',dir+'/override.yaml',...args],{encoding:'utf8'})
const offset=new Date().getUTCHours()-12
const timezone='Etc/GMT'+(offset>=0?'+':'')+offset
fs.mkdirSync(dir+'/rules')
fs.writeFileSync(dir+'/override.yaml',`services:
  app:
    image: lightha-demo-app:latest
    environment:
      AUTO_BACKUP: "1"
      HOME_TZ: ${timezone}
    ports: !override ["127.0.0.1::8080"]
    volumes:
      - ./${dir}/rules:/config/automations:ro
  sim:
    image: lightha-demo-sim:latest
`)
const file=(key,source)=>fs.writeFileSync(dir+'/rules/boiler-'+key+'.yaml',source)
const sample=key=>fs.readFileSync('examples/automations/boiler-'+key+'.yaml','utf8')
file('evening',sample('evening').replace('19:00','11:30').replace('22:00','13:30').replace('50','90'))
file('multi',fs.readFileSync('examples/thermostat-multi.yaml','utf8').replace('dry_run: true','dry_run: false'))
file('bedroom',fs.readFileSync('examples/automations/thermostat-bedroom.yaml','utf8').replace('dry_run: true','dry_run: false'))
file('mirror',fs.readFileSync('examples/automations/t3-mirror.yaml','utf8').replace('check_interval: 1m','check_interval: 2s').replace('dry_run: true','dry_run: false'))
file('history',sample('off').replace('check_interval: 5m','check_interval: 1s').replace('for: 5m','for: 24h'))
file('off',sample('off').replace('check_interval: 5m','check_interval: 4s').replace('for: 5m','for: 2s').replace('for: 3m','for: 2s'))
file('check',sample('check').replace('45\n','90\n').replace('  - time: "21:45"',Array.from({length:120},(_,m)=>'  - time: "'+(12+Math.floor(m/60))+':'+String(m%60).padStart(2,'0')+'"').join('\n')))
async function until(test,timeout=25000){
 const stop=Date.now()+timeout
 while(Date.now()<stop){if(await test())return;await wait(400)}
 throw Error('timeout '+test)
}
try{
 docker('up','--no-build','-d','--wait')
 const endpoint=()=> 'http://'+docker('port','app','8080').trim()+'/api/'
 let base=endpoint()
 const get=async path=>(await fetch(base+path)).json()
 const post=async(path,payload)=>{
  const response=await fetch(base+path,{method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify(payload)})
  assert.equal(response.status,204,await response.text())
 }
 const rule=async k=>(await get('automations')).Rules.find(r=>r.ID==='boiler-'+k+'.yaml')
 const toggle=(k,Enabled)=>post('automations',{ID:'boiler-'+k+'.yaml',Enabled})
 const boiler=async()=> (await get('state')).Cards[0]
 assert.ok((await get('state')).Demo)
 await until(async()=>!!(await boiler()).Updated)
 assert.equal((await get('automations')).Rules.filter(r=>r.Valid&&!r.Enabled).length,7)
 for(const [key,zones] of [['multi',['living1','kitchen']],['bedroom',['bedroom']]]){
  await toggle(key,true)
  await until(async()=>{
   const runs=(await rule(key)).Runs||[]
   return zones.every(zone=>runs.some(run=>run.Device===zone && run.Result.Outcome.includes('программа подтверждена')))
  })
  for(const zone of zones){
   const {Result}= (await rule(key)).Runs.find(run=>run.Device===zone)
   assert.match(Result.Outcome,/поправка подтверждена/)
   assert.match(Result.Outcome,/поправка -4 °C/)
   assert.ok(docker('logs','sim').includes('clock sync '+zone))
  }
  await toggle(key,false)
 }
 console.log('ZHT and BHT program and clock sent')
 const follower=async()=> (await get('state')).Cards.find(c=>c.ID==='living3')
 await post('control',{ID:'living2',Target:35})
 await toggle('mirror',true)
 const checkFollower=async (heating,count)=>{
  await until(async()=>{
   const r=await rule('mirror'),c=await follower()
   return r.Count===count && r.LastResult.Outcome.includes('подтверждено') &&
     c.Active===heating && c.Enabled===heating && c.Target===(heating?c.Max:c.Min)
  })
 }
 await checkFollower(true,1)
 await until(async()=> (await rule('mirror')).LastResult.Reason==='Оба термостата греют')
 assert.equal((await rule('mirror')).Count,1)
 await post('control',{ID:'living2',Target:5})
 await checkFollower(false,2)
 await post('control',{ID:'living2',Target:35})
 await checkFollower(true,3)
 await toggle('mirror',false)
 console.log('Follower max/ON, no-op, min/OFF and restart confirmed')
 await toggle('history',true)
 await post('control',{ID:'boiler',Power:false})
 await toggle('evening',true)
 await until(async()=> (await boiler()).Enabled)
 assert.match((await rule('evening')).Runs[0].Message,/подтверждено/)
 const heat=(await rule('evening')).LastResult
 assert.match(heat.Outcome,/подтверждено/)
 assert.match(heat.Readings.join(' '),/°C.*Реле выключено/)
 assert.equal(heat.Failed,false)
 console.log('calculated start confirmed')
 await toggle('off',true)
 await until(async()=>{
  if(!(await boiler()).Enabled)return true
  docker('exec','-T','broker','mosquitto_pub','-t','zigbee2mqtt/boiler_switch','-m','{"power":0}')
  return false
 })
 assert.match((await rule('off')).Runs[0].Message,/подтверждено/)
 const stop=(await rule('off')).LastResult
 assert.match(stop.Outcome,/подтверждено/)
 assert.match(stop.Readings.join(' '),/Реле включено.*0 Вт/)
 const journal=(await rule('off')).Runs
 assert.deepEqual(journal[0].Result,stop)
 assert.ok(journal.slice(1).some(run=>run.Result.Reason && run.Result.Readings.length===2 && !run.Failed))
 await toggle('off',false)
 console.log('zero power shutoff confirmed')
 await toggle('check',true)
 await until(async()=> (await boiler()).Enabled)
 assert.match((await rule('check')).Runs[0].Message,/подтверждено/)
 console.log('independent schedule confirmed')
 file('evening','invalid: [')
 file('bad','wrong_key: true')
 await until(async()=>!!(await rule('evening')).Error,75000)
 assert.ok((await rule('evening')).Enabled&&(await rule('evening')).Valid)
 assert.ok(!(await rule('bad')).Valid)
 assert.equal((await rule('check')).Error,'')
 console.log('minute reload isolated invalid files')
 await until(async()=>!!(await get('system')).Backup,30000)
 const info=await get('system')
 assert.match(info.Backup,/^[0-9]{4}-[0-9]{2}-[0-9]{2}$/)
 assert.equal(info.Integrity,'ok')
 await until(async()=> (await rule('history')).Runs?.[0]?.Seq>=33,45000)
 const first=await rule('history')
 console.log('journal page',first.Runs[0].Seq,first.Runs.at(-1).Seq,first.HasMore)
 assert.equal(first.Runs.length,30)
 assert.equal(first.HasMore,true)
 const older='automations/journal?id=boiler-history.yaml&before='+first.Runs.at(-1).Seq
 const second=await get(older)
 assert.ok(second.Runs.length>0 && second.Runs.length<=30)
 assert.equal(second.Runs[0].Seq,first.Runs.at(-1).Seq-1)
 docker('restart','app')
 base=endpoint()
 await until(async()=>{try{return (await rule('evening')).Valid}catch{return false}})
 assert.ok((await rule('evening')).Enabled&&(await rule('evening')).Error)
 assert.deepEqual((await rule('evening')).LastResult,heat)
 assert.deepEqual((await rule('off')).Runs,journal)
 assert.deepEqual(await get(older),second)
 file('evening',sample('evening'))
 fs.unlinkSync(dir+'/rules/boiler-bad.yaml')
 await until(async()=>!(await rule('evening')).Error,75000)
 assert.equal(await rule('bad'),undefined)
 assert.match((await rule('evening')).Schedule,/19:00/)
 await toggle('evening',false)
 await toggle('check',false)
 await toggle('history',false)
 await post('manage',{ID:'boiler',Op:'timer',Minutes:30})
 assert.ok((await get('state')).Overrides.boiler.Stop>Date.now())
 await post('manage',{ID:'boiler',Op:'resume'})
 assert.equal((await get('state')).Overrides.boiler.Stop,0)
 await post('manage',{ID:'boiler',Op:'hold',Minutes:60})
 assert.ok((await get('state')).Overrides.boiler.Until>Date.now())
 await post('manage',{ID:'boiler',Op:'resume'})
 await post('manage',{ID:'boiler-off.yaml',Op:'pause',Minutes:60})
 assert.ok((await rule('off')).Pause>Date.now())
 assert.ok((await get('log')).some(x=>x.Source==='Таймер'&&x.OK))
 console.log('restart, last valid config, hot repair and removal OK')
}catch(err){
 console.error(docker('logs','--tail','20','app'))
 throw err
}finally{
 docker('down','--volumes')
}
