import assert from 'node:assert/strict'
const base = 'http://127.0.0.1:18080/api/'
const state = async () => (await fetch(base+'state')).json()
const send = async payload => (await fetch(base+'control',{
 method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify(payload)
})).status
const initial=await state()
assert.ok(initial.Demo && initial.Online && initial.Writable)
assert.equal(initial.Cards.length,9)
assert.equal(initial.Cards.filter(c=>c.CanPower).length,7)
assert.equal(initial.Cards.filter(c=>c.CanSet).length,6)
assert.equal(await send({ID:'air',Power:true}),422)
assert.equal(await send({ID:'living1',Target:23.1}),422)
assert.equal(await send({ID:'living1',Target:40}),422)
for(const card of initial.Cards){
 const ID=card.ID
 const current=async()=> (await state()).Cards.find(c=>c.ID===ID)
 assert.notEqual(card.Value,null)
 if(card.CanSet){
  const Target=card.Target+(card.Target===card.Max?-card.Step:card.Step)
  assert.equal(await send({ID,Target}),204)
  assert.equal((await current()).Target,Target)
  assert.equal((await current()).Enabled,card.Enabled)
  assert.equal(await send({ID,Target:card.Target}),204)
 }
 if(card.CanPower){
  assert.equal(await send({ID,Power:!card.Enabled}),204)
  assert.equal((await current()).Enabled,!card.Enabled)
  assert.equal(await send({ID,Power:card.Enabled}),204)
 }
 console.log(ID,'OK')
}
const t=Date.now()
const history=await (await fetch(base+'history?id=boiler&from='+(t-150*86400000)+'&to='+t)).json()
assert.ok(history.Points.some(p=>p[2]===900000))
assert.ok(history.Points.some(p=>p.length===2))
assert.ok(history.Events.length>2)
console.log('points',history.Points.length,'switches',history.Events.length)
