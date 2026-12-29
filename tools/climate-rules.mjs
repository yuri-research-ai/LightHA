// Run from the repository root with Node 18+. No broker access.
import fs from 'node:fs'
import path from 'node:path'
import assert from 'node:assert/strict'

const rooms = ['living1','bedroom','bathroom','kitchen']
const thermostats = [...rooms,'living2','living3']
const schedules = process.argv.includes("--schedules")
const rules = schedules ? thermostats.map(id=>"thermostat-"+id+".yaml") : ['water-heater-cutout','t3-mirror',...rooms.map(id=>'outdoor-gate-'+id)].map(id=>id+'.yaml')
const [operation,arg] = process.argv.slice(2).filter(x=>x!=="--schedules")

function prepare(root) {
  const home = path.join(root,'home.json')
  const dir = path.join(root,'automations')
  const stat = fs.lstatSync(home)
  assert(stat.isFile(),'Ожидается обычный файл home.json')
  const cards = JSON.parse(fs.readFileSync(home,'utf8'))
  let changed = false
  for (const id of ['boiler','outside',...thermostats]) {
    const matches = cards.filter(c=>c.ID===id)
    assert(matches.length===1 && matches[0].Sensor,'Проверьте зону '+id)
    const c = matches[0]
    if (thermostats.includes(id) && !c.Control) {
      c.Control = c.Sensor
      changed = true
    }
  }
  const files = new Map()
  for (const id of rules) {
    const dest = path.join(dir,id)
    const source = fs.readFileSync(path.join('examples/automations',id),'utf8')
    assert.match(source,/^dry_run: true$/m)
    if (fs.existsSync(dest)) {
      assert(fs.lstatSync(dest).isFile() && fs.readFileSync(dest,'utf8')===source,'Есть другая версия '+dest)
    } else files.set(dest,source)
  }
  fs.mkdirSync(dir,{recursive:true})
  if (changed) {
    const tmp = path.join(root,'.home-'+process.pid+'.tmp')
    fs.writeFileSync(tmp,JSON.stringify(cards,null,2)+'\n',{flag:'wx',mode:stat.mode & 0o777})
    fs.renameSync(tmp,home)
  }
  for (const [dest,source] of files) {
    const tmp = path.join(dir,'.climate-'+process.pid+'.tmp')
    fs.writeFileSync(tmp,source,{flag:'wx',mode:0o644})
    fs.linkSync(tmp,dest)
    fs.unlinkSync(tmp)
  }
  console.log('Обновлён home.json:',changed,'Добавлено правил:',files.size)
}

async function enable(port) {
  assert(/^[0-9]{1,5}$/.test(port))
  const url = 'http://127.0.0.1:'+port+'/api/automations'
  async function request(data) {
    const res = await fetch(url,{redirect:'error',...(data && {
      method:'POST',headers:{'Content-Type':'application/json','X-LightHA':'1'},body:JSON.stringify(data)
    })})
    assert(res.ok,'HTTP '+res.status)
    if (!data) return res.json()
  }
  async function verified() {
    const {Rules,Error:problem} = await request()
    assert(!problem,problem)
    return rules.map(id=>{
      const r = Rules.find(rule=>rule.ID===id)
      assert(r?.Valid && r.Dry && !r.Error,'Нет валидной симуляции '+id)
      return r
    })
  }
  for (const {ID,Enabled} of await verified()) {
    if (!Enabled) await request({ID,Enabled:true})
  }
  for (const r of await verified()) {
    assert(r.Enabled,r.ID)
    console.log(r.ID,'dry_run',r.Status)
  }
}

if (operation==='prepare') prepare(arg || 'config')
else if (operation==='enable-dry') await enable(arg || '8080')
else throw Error('climate-rules.mjs prepare [config] | enable-dry [port]')
