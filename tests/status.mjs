// Run against the local compose.demo.yaml stand only.
import {execFileSync} from 'node:child_process'
import {setTimeout as wait} from 'node:timers/promises'
import assert from 'node:assert/strict'

const compose=(...args)=>execFileSync('docker',['compose','-f','compose.demo.yaml',...args],{encoding:'utf8'})
const state=async()=> (await fetch('http://127.0.0.1:18080/api/state')).json()
const thermostat=async()=> (await state()).Cards.find(c=>c.ID==='living1')
const queries=()=>compose('logs','sim').split('status query living1').length-1
const availability=value=>compose('exec','-T','broker','mosquitto_pub','-t','zigbee2mqtt/living1/availability','-m',JSON.stringify({state:value}))
async function until(test){
 for(let i=0;i<80;i++){
  if(await test(await thermostat()))return
  await wait(250)
 }
 throw Error('timeout '+test)
}
assert((await state()).Demo)
await until(c=>c.CanPower&&c.Enabled!=null&&queries()>0)
const before=queries()
try{
 availability('offline')
 await until(c=>c.SensorOffline&&c.ControlOffline&&!c.CanPower&&!c.CanSet&&c.Active==null)
}finally{
 availability('online')
}
await until(c=>!c.SensorOffline&&!c.ControlOffline&&c.CanPower&&c.Enabled!=null&&queries()>before)
console.log('Availability and Tuya status refresh OK')
