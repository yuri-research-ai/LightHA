// Online first. Never cache home data, API responses or control requests.
const key='lightha-shell-v1'
const shell=['/home.svg','/manifest.webmanifest','/extra.css','/charts.js','/app.js','/automations.js','/extra.js']
self.addEventListener('install',event=>event.waitUntil(caches.open(key).then(cache=>cache.addAll(shell))))
self.addEventListener('fetch',event=>{
 const url=new URL(event.request.url)
 if(event.request.method!=='GET'||url.origin!==location.origin)return
 if(shell.includes(url.pathname)){
  event.respondWith(fetch(event.request).catch(()=>caches.match(event.request)))
 }else if(event.request.mode==='navigate'&&url.pathname==='/'){
  event.respondWith(fetch(event.request).catch(()=>new Response('<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>LightHA</title><h1>LightHA</h1><p>Нет связи с домом. Управление недоступно.</p><a href="/">Подключиться снова</a>',{headers:{'Content-Type':'text/html;charset=utf-8'}})))
 }
})
