// Online first. Never cache home data, API responses or control requests.
const key='lightha-shell-v2'
const shell=['/language.js','/home.svg','/manifest.webmanifest','/extra.css','/charts.js','/app.js','/automations.js','/extra.js']
self.addEventListener('install',event=>event.waitUntil(caches.open(key).then(cache=>cache.addAll(shell))))
self.addEventListener('activate',event=>event.waitUntil(caches.delete('lightha-shell-v1')))
self.addEventListener('fetch',event=>{
 const url=new URL(event.request.url)
 if(event.request.method!=='GET'||url.origin!==location.origin)return
 if(shell.includes(url.pathname)){
  event.respondWith(fetch(event.request).catch(()=>caches.match(event.request,{cacheName:key})))
 }else if(event.request.mode==='navigate'&&url.pathname==='/'){
  const offline=`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
   <title>LightHA</title><h1>LightHA</h1>
   <select id="language" aria-label="Language / Язык"><option value="en">EN</option><option value="ru">RU</option></select>
   <p data-ru="Нет связи с домом. Управление недоступно.">Home offline. Controls unavailable.</p>
   <a href="/" data-ru="Подключиться снова">Reconnect</a><script src="/language.js"></script></html>`
  event.respondWith(fetch(event.request).catch(()=>new Response(offline,{headers:{'Content-Type':'text/html;charset=utf-8'}})))
 }
})
