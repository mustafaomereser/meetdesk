'use strict';

const $ = (id) => document.getElementById(id);
const canvas = $('screen');
const ctx = canvas.getContext('2d', { alpha: false });
const overlay = $('overlay');

let ws = null;
let connected = false;
let everConnected = false;
let failed = false;
let pendingRects = [];
let drawChain = Promise.resolve();
let hostStat = null;
let frames = 0, bytes = 0, rtt = null;
let inCall = false; // sesli görüşme sürüyor (bilgisayarın sesi bu sırada gelmez)
let lastPos = { x: 0, y: 0 };
const pressedKeys = new Set();
const pressedButtons = new Set();

// retry: altta "Yeniden bağlan" düğmesi çıkar. Yeniden bağlanırken son görüntü arkada görünür.
function showOverlay(text, isErr, retry) {
  overlay.textContent = text;
  overlay.classList.toggle('err', !!isErr);
  overlay.classList.toggle('over', !!recon);
  overlay.classList.remove('hidden');
  if (!retry) return;
  const b = document.createElement('button');
  b.type = 'button';
  b.className = 'primary';
  b.textContent = L('Yeniden bağlan');
  b.onclick = () => {
    failed = everConnected = false;
    if (webMode) showWebLogin(); else connect(window.__conn);
  };
  overlay.appendChild(b);
}

function send(obj) {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(obj));
}

// ID -> WebSocket adresi. Test için "127.0.0.1:port" veya tam URL de kabul edilir.
function wsURL(id) {
  if (/^wss?:\/\//i.test(id)) return id;
  if (/^https?:\/\//i.test(id)) {
    const u = new URL(id);
    return (u.protocol === 'https:' ? 'wss://' : 'ws://') + u.host + '/ws';
  }
  if (id.includes(':')) return 'ws://' + id + '/ws';
  if (id.includes('.')) return 'wss://' + id + '/ws';
  return 'wss://' + id + '.trycloudflare.com/ws';
}

function takeConnection() {
  try {
    if (window.opener && window.opener.takePendingConnection) return window.opener.takePendingConnection();
  } catch {}
  return null;
}

// webMode: sayfa uygulama olmadan, tarayıcıyla açıldı. Bu durumda şifre sorulur; yerel
// uygulama API'si (pano, olaylar) yoktur. İki yol var:
//   - hubMode: sayfa buluşma sunucusundan geldi (https://<sunucu>/c/<ID>). Bağlantı önce
//     doğrudan (WebRTC, el sıkışma sunucunun /signal ucu), olmazsa cihazın tüneli üzerinden.
//   - tünel adresi doğrudan açıldı ("/"): aynı adrese WebSocket.
const hubID = window.__MEETDESK_HUB_ID || '';
const hubMode = !!hubID;
const webMode = location.pathname === '/' || hubMode;
if (webMode) document.body.classList.add('web');


function showWebLogin(err) {
  overlay.classList.add('hidden');
  document.body.classList.add('login');
  $('webLogin').classList.remove('hidden');
  $('wlErr').textContent = err || '';
  try { $('wlName').value = $('wlName').value || localStorage.getItem('name') || ''; } catch {}
  setTimeout(() => $('wlPw').focus(), 0);
  setTimeout(() => offerWake(), 0); // view-clip.js
}

// Güncel sayfa: telefon sekmeyi (ya da ana ekran uygulamasını) günlerce canlı tutabilir ve
// yeniden bağlanırken eski kodu çalıştırır. Buluşma sunucusu sayfadaki view.js adresine
// içerik özeti ekler; sunucudaki sayfanın özeti farklıysa sayfa kendini yeniler. Bağlanmadan
// önce ve sayfa öne gelince bakılır (bağlıyken yenilenmez).
function pageHash(html) { const m = /view\.js\?v=([0-9a-f]+)/.exec(html); return m ? m[1] : ''; }
const myHash = pageHash([...document.scripts].map((s) => s.getAttribute('src') || '').join(' '));
async function freshPage() {
  if (!hubMode || !myHash) return true;
  try {
    const r = await fetch(location.href, { cache: 'no-store' });
    const h = pageHash(await r.text());
    if (h && h !== myHash) {
      location.reload();
      return false;
    }
  } catch {}
  return true;
}
document.addEventListener('visibilitychange', () => { if (!document.hidden && !connected) freshPage(); });

$('webLogin').onsubmit = async (e) => {
  e.preventDefault();
  if (!(await freshPage())) return; // yeni sürüm yükleniyor
  const name = $('wlName').value.trim();
  try { localStorage.setItem('name', name); } catch {}
  $('webLogin').classList.add('hidden');
  document.body.classList.remove('login');
  failed = false;
  everConnected = false;
  if (hubMode) connect({ id: hubID, pw: $('wlPw').value, name, label: /^\d{9}$/.test(hubID) ? hubID.replace(/(\d{3})(?=\d)/g, '$1 ') : hubID });
  else connect({ id: location.origin, pw: $('wlPw').value, name, label: location.host.replace('.trycloudflare.com', '') });
  $('wlPw').value = '';
};

// Kalıcı ID ise önce sunucudan hedef cihazın o anki adresi istenir (cihaz bu sırada
// tünelini açar). Yeni açılan tünelin erişilebilir olması birkaç saniye sürebildiği için
// ilk bağlantı birkaç kez denenir.
// Bağlantı sırası:
//   1. Doğrudan (WebRTC): el sıkışma buluşma sunucusu ya da tünel üzerinden tek mesaj;
//      sonra görüntü ve kontrol iki bilgisayar arasında doğrudan akar.
//   2. Kurulamazsa (ağ engeli) tünel: bugünkü WebSocket yolu.
// Tarayıcıdan erişimde (webMode) doğrudan tünel kullanılır.
let transportKind = '';
let target = null; // bağlanılan cihaz: { id, name } (kopunca yeniden bağlanmak için)

const isHubId = (id) => /^\d{9}$/.test(id) || /^[a-z][a-z0-9-]{2,22}[a-z0-9]$/.test(id);

async function connect({ id, pw, name, label }) {
  label = label || id;
  target = { id, name };
  resumeKey = '';
  recon = null;
  document.title = label + L(' · Meetdesk');
  if (window.rdSetTitle) window.rdSetTitle(document.title);
  $('vTitle').textContent = label;

  if (!webMode || hubMode) {
    showOverlay(L('Bağlanıyor…'));
    const direct = await tryDirect(id);
    if (direct && direct.refused) {
      // Karşı cihaz açıkça reddetti (çevrimdışı, tarayıcıdan erişim kapalı): tünel denenmez.
      failed = true;
      if (hubMode) showWebLogin(direct.refused); else showOverlay(direct.refused, true);
      return;
    }
    if (direct) {
      transportKind = 'direct';
      attach(direct, pw, name, null);
      return;
    }
  }
  if (hubMode) {
    // Doğrudan bağlantı kurulamadı (ağ engeli): cihazın tüneli üzerinden.
    transportKind = 'tunnel';
    showOverlay(L('Doğrudan bağlantı kurulamadı, alternatif yol hazırlanıyor…'));
    try {
      openSocket(await tunnelURL(id), pw, name, 15); // yeni tünelin adresi birkaç saniye içinde erişilebilir olur
    } catch (e) {
      failed = true;
      showWebLogin(e.message || L('Bağlanılamadı.'));
    }
    return;
  }

  transportKind = 'tunnel';
  let addr = id;
  let retries = 0;
  if (!webMode && isHubId(id)) {
    showOverlay(L('Karşı cihaza ulaşılıyor…'));
    try {
      addr = await tunnelURL(id);
      retries = 15; // yeni tünelin DNS kaydının yayılması ~10-20 sn sürebilir
    } catch (e) {
      // Sunucuda yoksa ve tünel adresine benziyorsa (kelime-kelime-kelime) öyle dene.
      if (/^\d+$/.test(id) || !id.includes('-')) {
        failed = true;
        showOverlay(e.message || L('Bağlanılamadı.'), true);
        return;
      }
    }
  }
  openSocket(addr, pw, name, retries);
}

// tunnelURL: cihazdan tünelini açmasını ister, adresini döner (tarayıcıda sunucu, uygulamada yerel API).
async function tunnelURL(id) {
  const r = await fetch(hubMode ? '/connect' : '/api/resolve', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id }),
  });
  const t = await r.text();
  let j = {};
  try { j = JSON.parse(t); } catch {}
  if (!r.ok || !j.url) throw new Error(j.error || (hubMode ? '' : t.trim()) || L('Bağlanılamadı.'));
  return j.url;
}

function openSocket(target, pw, name, retries) {
  showOverlay(L('Bağlanıyor…'));
  const sock = new WebSocket(wsURL(target));
  sock.binaryType = 'arraybuffer';
  attach(sock, pw, name, retries > 0
    ? () => { showOverlay(L('Bağlantı hazırlanıyor…')); setTimeout(() => openSocket(target, pw, name, retries - 1), 1500); }
    : null);
}

// attach: WebSocket ya da DirectSocket'i oturuma bağlar (ikisi aynı arayüzü sunar).
function attach(sock, pw, name, onEarlyFail) {
  ws = sock;
  let opened = false;
  const start = async () => {
    opened = true;
    showOverlay(L('Kimlik doğrulanıyor…'));
    h264Supported = await checkH264();
    $('codec').querySelector('option[value=h264]').disabled = !h264Supported;
    $('codec').nextElementSibling?._sync?.();
    sock.send(JSON.stringify({ t: 'auth', pw, name, resume: recon ? resumeKey : undefined, h264: h264Supported, v: +$('quality').value, info: viewerInfo() }));
  };
  sock.onmessage = onMessage;
  sock.onclose = () => {
    if (ws !== sock) return;
    if (typeof call !== 'undefined' && call.state !== 'idle') { call.cleanup(); call.set('idle'); }
    connected = false;
    clearInputs(false);
    keepScreenOn();
    if (recon) { recon.wake(false); return; } // bu deneme olmadı, sıradaki denenir
    if (failed) return;
    if (!opened && onEarlyFail) { onEarlyFail(); return; }
    if (everConnected && resumeKey) { reconnect(); return; }
    showOverlay(everConnected
      ? L('Bağlantı kapandı.')
      : L('Bağlanılamadı. ID doğru mu, karşı taraf çevrimiçi mi?'), true, true);
  };
  if (sock.readyState === WebSocket.OPEN) start();
  else sock.onopen = start;
}

// ---- kopunca kendiliğinden yeniden bağlanma ----
// Karşı bilgisayar oturum başında tek kullanımlık bir dönüş anahtarı verir ('resume'). Bağlantı
// istenmeden koparsa (Wi-Fi'dan mobil veriye geçiş, kısa kesinti) son görüntü ekranda kalır ve
// bu anahtarla, şifre sorulmadan, RECON_MS boyunca yeniden denenir. Anahtar yalnızca bu sayfanın
// belleğindedir; karşı taraf bağlantıyı keserse geçersiz olur.
const RECON_MS = 115000;
let resumeKey = '';
let recon = null;   // yeniden bağlanılıyor: { wake(ok) }
let wasPrivate = false; // gizlilik modunu ben açmıştım: dönünce yeniden aç

async function reconnect() {
  const r = recon = { wake: () => {} };
  const t0 = Date.now();
  wasPrivate = $('privSw').checked && privMine;
  const direct = transportKind !== 'tunnel';
  for (let n = 0; recon === r; n++) {
    if (Date.now() - t0 > RECON_MS) {
      recon = null;
      showOverlay(L('Bağlantı koptu ve yeniden kurulamadı.'), true, true);
      return;
    }
    showOverlay(L('Bağlantı koptu, yeniden bağlanılıyor…'));
    if (await tryAgain(r, (n % 2 === 0) === direct)) return;
    if (recon !== r) return;
    // Ağ geri gelince beklemeden dene.
    await new Promise((res) => {
      const t = setTimeout(done, Math.min(5000, 400 * 2 ** n));
      function done() { clearTimeout(t); window.removeEventListener('online', done); res(); }
      window.addEventListener('online', done);
    });
  }
}

// tryAgain, tek bir deneme: önce çalışan yol, olmazsa sırayla öteki. Oturum açılınca true.
async function tryAgain(r, direct) {
  let sock = null;
  try {
    if (direct && (!webMode || hubMode)) {
      sock = await tryDirect(target.id);
      if (!sock || sock.refused) return false;
    } else {
      const url = hubMode || (!webMode && isHubId(target.id)) ? await tunnelURL(target.id) : target.id;
      sock = new WebSocket(wsURL(url));
      sock.binaryType = 'arraybuffer';
    }
  } catch { return false; }
  if (recon !== r) { try { sock.close(); } catch {} return false; }
  transportKind = direct && (!webMode || hubMode) ? 'direct' : 'tunnel';
  const ok = await new Promise((res) => {
    const t = setTimeout(() => res(false), 15000);
    r.wake = (v) => { clearTimeout(t); res(v); };
    attach(sock, '', target.name, null);
  });
  if (!ok && ws === sock) { ws = null; sock.onclose = null; try { sock.close(); } catch {} }
  return ok;
}

// Kopukluk denetimi: karşı taraf 2 sn'de bir gönderilen 'ping'i yanıtlar. Hiçbir şey gelmiyorsa
// bağlantı ölmüştür; tarayıcının bunu bildirmesi yarım dakikayı bulabildiği için beklenmez.
const SILENT_MS = 8000;
let lastRx = 0, rxTick = 0;
const heard = () => { lastRx = performance.now(); };
function suspect() { // şüpheli an (ağ değişti, sayfa öne geldi): 3 sn içinde ses gelmezse kopmuş say
  lastRx = Math.min(lastRx, performance.now() - SILENT_MS + 3000);
  send({ t: 'ping', ts: performance.now() });
}
setInterval(() => {
  const now = performance.now(), late = now - rxTick > 3000;
  rxTick = now;
  if (!connected || document.hidden) return;
  if (late) { suspect(); return; } // sayfa uyuyordu ya da takıldı: önce yokla
  if (now - lastRx > SILENT_MS && resumeKey) dropSocket();
}, 1000);
function dropSocket() {
  const s = ws;
  if (!s) return;
  const onclose = s.onclose;
  s.onclose = null;
  if (onclose) onclose(); // ölü ağda close() olayı geç gelir
  try { s.close(); } catch {}
}
window.addEventListener('online', () => { if (connected) suspect(); });
document.addEventListener('visibilitychange', () => { if (!document.hidden && connected) suspect(); });

// Yeni oturum eski sayfada sürüyor: karşı tarafın baştan göndereceği listeler temizlenir.
function resumed() {
  recon.wake(true);
  recon = null;
  overlay.classList.remove('over');
  gp.last = '';
  if (wasPrivate) send({ t: 'privacy', on: true });
  toast(L('Yeniden bağlanıldı'));
}
// İzleyici kendisi ayrılıyor: karşı taraf dönmesini beklemesin.
function leave() {
  resumeKey = '';
  recon = null;
  failed = true;
  send({ t: 'bye' });
  if (ws) ws.close();
}
window.addEventListener('pagehide', (e) => { if (!e.persisted) send({ t: 'bye' }); });

// ---- ekran açık kalsın ----
// Kolla oynarken ya da izlerken ekrana dokunulmaz; telefon ekranı kararmasın. Sayfa arka plana
// geçince tarayıcı kilidi kendisi bırakır, öne gelince yeniden alınır.
let screenLock = null, lockBusy = false;
async function keepScreenOn() {
  if (!navigator.wakeLock || lockBusy) return;
  const want = connected && !document.hidden;
  if (!want) {
    if (screenLock) { screenLock.release().catch(() => {}); screenLock = null; }
    return;
  }
  if (screenLock) return;
  lockBusy = true;
  try {
    screenLock = await navigator.wakeLock.request('screen');
    screenLock.addEventListener('release', () => { screenLock = null; });
  } catch {} // ör. pil tasarrufu: ekran normal süresinde kararır
  lockBusy = false;
  if (!connected) keepScreenOn();
}
document.addEventListener('visibilitychange', keepScreenOn);

// ---- doğrudan bağlantı (WebRTC veri kanalları) ----

const ICE = [{ urls: ['stun:stun.cloudflare.com:3478', 'stun:stun.l.google.com:19302'] }];

// DirectSocket, iki veri kanalını WebSocket gibi gösterir: "ctl" giden (şifre, klavye/fare),
// "media" gelen (kareler + kontrol mesajları). Büyük ikili mesajlar parçalı gelir
// (ilk bayt: 0 tam, 1 devamı var, 2 son parça).
class DirectSocket {
  constructor(pc, ctl, media) {
    this.pc = pc;
    this.ctl = ctl;
    this.media = media;
    this.readyState = WebSocket.OPEN;
    this.parts = [];
    this.onmessage = null;
    this.onclose = null;
    this.onopen = null;
    media.onmessage = (e) => {
      if (typeof e.data === 'string') { this.emit(e.data); return; }
      const u = new Uint8Array(e.data);
      if (u[0] === 0) { this.emit(e.data.slice(1)); return; }
      this.parts.push(u.slice(1));
      if (u[0] !== 2) return;
      let n = 0;
      for (const p of this.parts) n += p.length;
      const out = new Uint8Array(n);
      let o = 0;
      for (const p of this.parts) { out.set(p, o); o += p.length; }
      this.parts = [];
      this.emit(out.buffer);
    };
    const down = () => this.shut();
    ctl.onclose = down;
    media.onclose = down;
    pc.onconnectionstatechange = () => {
      if (pc.connectionState === 'failed' || pc.connectionState === 'closed') down();
      else if (pc.connectionState === 'disconnected' && connected) suspect();
    };
  }
  emit(data) { if (this.onmessage) this.onmessage({ data }); }
  send(s) {
    if (this.readyState !== WebSocket.OPEN) return;
    try { this.ctl.send(s); } catch {}
  }
  // Gönderilmeyi bekleyen bayt (WebSocket'teki gibi): dosya gönderimi kuyruğu buna göre sınırlar.
  get bufferedAmount() { return this.ctl.bufferedAmount; }
  close() { this.shut(); }
  shut() {
    if (this.readyState === WebSocket.CLOSED) return;
    this.readyState = WebSocket.CLOSED;
    try { this.pc.close(); } catch {}
    if (this.onclose) this.onclose();
  }
}

function waitFor(cond, ms) {
  return new Promise((resolve) => {
    const t0 = Date.now();
    const tick = () => (cond() || Date.now() - t0 > ms ? resolve(cond()) : setTimeout(tick, 50));
    tick();
  });
}

async function tryDirect(id) {
  if (typeof RTCPeerConnection === 'undefined') return null;
  let pc = null;
  let refused = '';
  const attempt = (async () => {
    pc = new RTCPeerConnection({ iceServers: ICE });
    const ctl = pc.createDataChannel('ctl');
    const media = pc.createDataChannel('media');
    media.binaryType = 'arraybuffer';
    addVideoReceiver(pc);
    await pc.setLocalDescription(await pc.createOffer());
    // Adaylar teklife girsin: el sıkışma tek gidiş-dönüş.
    await waitFor(() => pc.iceGatheringState === 'complete', 2500);
    // Uygulamada yerel API, tarayıcıda (hubMode) buluşma sunucusu el sıkışmayı iletir.
    const r = await fetch(hubMode ? '/signal' : '/api/rtc/connect', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(hubMode ? { id, sdp: pc.localDescription.sdp, web: true } : { id, sdp: pc.localDescription.sdp }),
    });
    if (!r.ok) {
      const t = (await r.text()).trim();
      let msg = t;
      try { msg = JSON.parse(t).error || t; } catch {}
      // Çevrimdışı / ID yanlış / tarayıcıdan erişim kapalı / çok fazla deneme: tünel de işe yaramaz.
      if (hubMode && (r.status === 404 || r.status === 429 || r.status === 403)) refused = msg;
      throw new Error(msg);
    }
    const { sdp } = await r.json();
    await pc.setRemoteDescription({ type: 'answer', sdp });
    const ok = await waitFor(() => ctl.readyState === 'open' && media.readyState === 'open', 8000);
    if (!ok) throw new Error('doğrudan bağlantı kurulamadı');
    return new DirectSocket(pc, ctl, media);
  })();
  try {
    return await Promise.race([attempt, new Promise((_, rej) => setTimeout(() => rej(new Error('zaman aşımı')), 14000))]);
  } catch (e) {
    console.log('doğrudan bağlantı yok, tünel kullanılacak:', e && e.message);
    if (pc) try { pc.close(); } catch {}
    return refused ? { refused } : null;
  }
}

let controlAllowed = true;
let clipAllowed = true;
let secureOn = false, secureUse = false, secureSee = false;
let hostWarnings = [];
let padWarn = ''; // oyun kolu takılamadıysa (ör. ViGEmBus kurulu değil)

function renderWarnings() {
  const box = $('vwarn');
  box.innerHTML = '';
  const msgs = [...hostWarnings];
  if (padWarn) msgs.push(padWarn);
  // Telefonda ve dar pencerede üst çubuktaki "Yalnızca izleme" rozeti görünmez: burada yazılır.
  if (!controlAllowed && !document.body.classList.contains('stage-view') &&
    (document.body.classList.contains('touch') || window.innerWidth <= 700)) {
    msgs.push(L('Yalnızca izliyorsun: karşı taraf fare ve klavye iznini kapattı.'));
  }
  if (secureOn && secureSee) {
    if (!secureUse) msgs.unshift(L('Karşıda kilit ekranı ya da yönetici onayı açık. Bunu görme yetkin yok; karşı taraf Ayarlar > Güvenlik’ten verebilir.'));
  } else if (secureOn) {
    msgs.unshift(L('Karşı tarafta UAC onay ekranı ya da kilit ekranı açık. Windows bu ekranı korur: ') +
      L('görüntü ve kontrol, ekran kapanınca geri gelir. Onayı karşı bilgisayarın başındaki kişi vermeli.'));
  }
  for (const t of msgs) {
    const d = document.createElement('div');
    d.textContent = '⚠ ' + t;
    box.appendChild(d);
  }
  box.classList.toggle('hidden', !msgs.length);
}

function onMessage(ev) {
  heard();
  if (typeof ev.data === 'string') {
    let m;
    try { m = JSON.parse(ev.data); } catch { return; }
    switch (m.t) {
      case 'wait':
        showOverlay(L('Bağlantı isteği gönderildi. Karşı tarafın kabul etmesi bekleniyor…'));
        break;
      case 'init':
        // Boyut aynıysa tuvale dokunma: width/height atamak tuvali siler. Karşı taraf kodlayıcıyı
        // yeniden başlattığında (bit hızı değişimi, anahtar kare isteği) yeni kare gelene kadar
        // ekran kararmasın, son görüntü kalsın.
        if (canvas.width !== m.w) canvas.width = m.w;
        if (canvas.height !== m.h) canvas.height = m.h;
        connected = everConnected = true;
        if (recon) resumed();
        keepScreenOn();
        applyFill();
        if (!soundOn || inCall) send({ t: 'snd', on: false });
        overlay.classList.add('hidden');
        canvas.focus();
        try {
          if (touchUI && !localStorage.getItem('touchTip')) {
            localStorage.setItem('touchTip', '1');
            toast(L('Basılı tut: sağ tık · İki kez dokun: çift tık · İki parmak: kaydır, yakınlaştır'), 8000);
          }
        } catch {}
        break;
      case 'resume': {
        const back = !!recon;
        resumeKey = typeof m.key === 'string' ? m.key : '';
        if (back) { $('vChat').textContent = ''; lastChat = null; strokes.clear(); inkDirty = true; }
        break;
      }
      case 'rumble':
        onRumble(m.l | 0, m.s | 0);
        break;
      case 'err':
        failed = true;
        resumeKey = '';
        if (recon) { const r = recon; recon = null; r.wake(false); }
        if (webMode && !everConnected) showWebLogin(m.msg || L('Bağlanılamadı.'));
        else showOverlay(m.msg || L('Hata'), true, true);
        break;
      case 'rtc':
        call.handle(m.rtc);
        break;
      case 'perm':
        controlAllowed = !!m.control;
        $('permBadge').classList.toggle('hidden', !!m.control);
        renderWarnings();
        $('permBadge').title = L('Karşı taraf fare ve klavye iznini kapattı; ekranı yalnızca izleyebilirsin.');
        clipAllowed = !!m.clipboard;
        imgOK = !!m.clipimg;
        renderClip();
        filesAllowed = m.files !== false;
        fileHello();
        setDrawAllowed(m.draw !== false); // eski sürümler alanı göndermez: serbest
        setGameAllowed(m.game !== false); // eski sürümler alanı göndermez: serbest
        break;
      case 'secure':
        secureOn = !!m.on;
        secureSee = !!m.ok;
        secureUse = !!m.use;
        renderWarnings();
        break;
      case 'pong':
        rtt = performance.now() - m.ts;
        break;
      case 'displays':
        renderDisplays(m.list || [], m.cur);
        break;
      case 'mode':
        mode = m.v;
        encoderName = m.enc || '';
        closeDecoder();
        decodeErrors = 0;
        pendingRects = [];
        $('codec').value = mode === 'rtp' ? 'h264' : mode;
        setRTPView(mode === 'rtp');
        break;
      case 'notice':
        toast(m.msg);
        break;
      case 'hstat':
        hostStat = m;
        break;
      case 'caret':
        onCaret(!!m.on);
        break;
      case 'padstat':
        onPadStat(m);
        break;
      case 'people':
        renderPeople(m.list || [], m.me);
        break;
      case 'chat':
        onChat(m);
        break;
      case 'pt':
        addPing(m.x, m.y, m.d | 0, m.c, m.n);
        break;
      case 'speak':
        speakingIds = new Set(m.ids || []);
        for (const li of document.querySelectorAll('#vPeople li')) {
          const av = li.querySelector('.avatar');
          if (av) av.classList.toggle('speaking', speakingIds.has(+li.dataset.id));
        }
        break;
      case 'privacy':
      case 'follow':
      case 'stage':
      case 'askpresent':
        onMeeting(m);
        break;
      case 'fs': case 'fc': case 'fe': case 'fa': case 'fd': case 'fx':
        onFileMsg(m);
        break;
      case 'fo': case 'fg': case 'fox': case 'fcap':
        onOffer(m);
        break;
      case 'dr':
      case 'drc':
      case 'dru':
        inkMessage(m);
        break;
      case 'busy': {
        // Karşı taraf bilgisayarı kullanıyor: girişin ya bekletiliyor ya da simülasyon modunda.
        const b = $('busy');
        if (m.mode === 'wait') {
          b.textContent = L('Karşı taraf kullanıyor · girişin bekletiliyor');
          b.className = 'badge';
          b.title = L('Karşı taraf fareyi/klavyeyi bıraktıktan 1 sn sonra kontrol sana döner.');
        } else if (m.mode === 'sim') {
          b.textContent = L('Aynı anda kullanım · hayalet imleç');
          b.className = L('badge sim');
          b.title = L('Karşı tarafın imleci oynamıyor; senin kendi (hayalet) imlecin var ve tıkladığın pencereye doğrudan komut gönderiliyor. ') +
            L('Klasik uygulamalarda tıklama ve yazı çalışır; tarayıcılar, Electron uygulamaları, kısayollar ve sürükle-bırak çalışmaz.');
        } else {
          b.className = L('badge hidden');
        }
        break;
      }
      case 'warn':
        hostWarnings = m.msgs || [];
        renderWarnings();
        break;
      case 'clip':
        if (webMode) onWebClip({ text: String(m.text || '') });
        if (!webMode && $('clipSync').checked && typeof m.text === 'string') {
          lastClip = m.text;
          fetch('/api/clipboard', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ text: m.text }),
          }).catch(() => {});
        }
        break;
      case 'cim': case 'cimd': case 'cimok':
        onClipImage(m);
        break;
      case 'wake':
        saveWake(m);
        break;
    }
    return;
  }

  const buf = ev.data;
  bytes += buf.byteLength;
  const dv = new DataView(buf);
  const type = dv.getUint8(0);
  if (type === 1) {
    const x = dv.getUint16(1, true), y = dv.getUint16(3, true);
    const blob = new Blob([new Uint8Array(buf, 9)], { type: 'image/jpeg' });
    pendingRects.push(createImageBitmap(blob).then((bmp) => ({ bmp, x, y }), () => null));
  } else if (type === 3) {
    onVideo(buf);
  } else if (type === 2) {
    // Birden fazla kare aynı anda yolda olabilir: kareler geliş sırasıyla çizilmeli.
    const list = pendingRects;
    pendingRects = [];
    drawChain = drawChain.then(() => Promise.all(list)).then((items) => {
      for (const it of items) {
        if (!it) continue;
        ctx.drawImage(it.bmp, it.x, it.y);
        it.bmp.close();
      }
      frames++;
      send({ t: 'ack' });
    });
  }
}

// ---- H.264 (WebCodecs) ----

let mode = 'jpeg';
let encoderName = '';
let h264Supported = false;
let decoder = null;
let decoderCodec = null;
let waitKey = true;
let kfRequested = false;
let decodeErrors = 0;
let vts = 0;

async function checkH264() {
  if (typeof VideoDecoder !== 'function') return false;
  try {
    const r = await VideoDecoder.isConfigSupported({ codec: 'avc1.42E01F', optimizeForLatency: true });
    return !!r.supported;
  } catch {
    return false;
  }
}

function closeDecoder() {
  if (decoder && decoder.state !== 'closed') {
    try { decoder.close(); } catch {}
  }
  decoder = null;
  decoderCodec = null;
  waitKey = true;
}

// SPS'ten (NAL tipi 7) codec dizesini çıkar: avc1.PPCCLL (profil, kısıtlar, seviye).
function codecFromSPS(u8) {
  for (let i = 0; i + 6 < u8.length; i++) {
    if (u8[i] === 0 && u8[i + 1] === 0 && u8[i + 2] === 1 && (u8[i + 3] & 0x1f) === 7) {
      const h = (b) => b.toString(16).padStart(2, '0').toUpperCase();
      return 'avc1.' + h(u8[i + 4]) + h(u8[i + 5]) + h(u8[i + 6]);
    }
  }
  return null;
}

function requestKeyframe() {
  if (kfRequested) return;
  kfRequested = true;
  send({ t: 'kf' });
}

function makeDecoder(codec) {
  closeDecoder();
  decoder = new VideoDecoder({
    output: (frame) => {
      ctx.drawImage(frame, 0, 0, canvas.width, canvas.height);
      frame.close();
      frames++;
      send({ t: 'vack' });
    },
    error: (e) => {
      console.warn('H.264 çözücü hatası', e);
      decodeErrors++;
      closeDecoder();
      if (decodeErrors >= 3) {
        toast(L('H.264 çözülemiyor, JPEG\'e geçiliyor'));
        send({ t: 'codec', codec: 'jpeg' });
      } else {
        requestKeyframe();
      }
    },
  });
  decoder.configure({ codec, optimizeForLatency: true });
  decoderCodec = codec;
}

function onVideo(buf) {
  const key = new DataView(buf).getUint8(1) === 1;
  const data = new Uint8Array(buf, 2);
  if (key) {
    kfRequested = false;
    const codec = codecFromSPS(data) || decoderCodec || 'avc1.640034';
    if (!decoder || codec !== decoderCodec) {
      try {
        makeDecoder(codec);
      } catch (e) {
        console.warn(e);
        send({ t: 'codec', codec: 'jpeg' });
        return;
      }
    }
  }
  if (!decoder || (waitKey && !key)) {
    // Çözülemeyecek kare: akış kontrolü tıkanmasın diye yine de onayla, anahtar kare iste.
    send({ t: 'vack' });
    requestKeyframe();
    return;
  }
  waitKey = false;
  try {
    decoder.decode(new EncodedVideoChunk({ type: key ? 'key' : 'delta', timestamp: (vts += 33333), data }));
  } catch (e) {
    console.warn(e);
    send({ t: 'vack' });
    closeDecoder();
    requestKeyframe();
  }
}

$('codec').onchange = (e) => {
  send({ t: 'codec', codec: e.target.value });
  e.target.blur();
  canvas.focus();
};

function toast(msg, ms) {
  const t = $('toast');
  t.textContent = msg;
  t.classList.add('show');
  clearTimeout(toast._t);
  toast._t = setTimeout(() => t.classList.remove('show'), ms || 3500);
}

// ---- monitörler ----

function renderDisplays(list, cur) {
  // Monitörler düğme olarak: [ekran simgesi] 1  1920×1080; seçili olan dolu.
  const box = $('display');
  box.innerHTML = '';
  list.forEach((d, i) => {
    const b = document.createElement('button');
    b.type = 'button';
    b.className = 'vdisp-b' + (i === (cur | 0) ? ' on' : '');
    b.title = L("{0}. monitör · {1}×{2}{3}", i + 1, d.w, d.h, d.primary ? L(' · ana monitör') : '');
    b.setAttribute('aria-pressed', i === (cur | 0) ? 'true' : 'false');
    b.innerHTML = '<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><rect x="1.5" y="2.5" width="13" height="8.5" rx="1.5"/><path d="M6 14h4M8 11v3"/></svg>' +
      `<b>${i + 1}.</b><small class="mono">${d.w}×${d.h}</small>`;
    b.onclick = () => {
      if (b.classList.contains('on')) return;
      for (const x of box.children) { x.classList.toggle('on', x === b); x.setAttribute('aria-pressed', x === b ? 'true' : 'false'); }
      send({ t: 'disp', i });
      b.blur();
      canvas.focus();
    };
    box.appendChild(b);
  });
  box.classList.toggle('hidden', list.length < 2);
  inkDisp = cur | 0;
  inkDirty = true;
}


// ---- pano ----
// Bu bilgisayarın panosu yerel uygulama üzerinden okunur/yazılır (tarayıcı izni gerekmez).
// lastClip, aynı metnin iki taraf arasında sonsuza kadar gidip gelmesini önler.

let clipSeq = null;
let lastClip = null;
let clipInitialSent = false;
let clipFiles = []; // bu bilgisayarda kopyalanmış dosyalar (ad, boyut, sıra)

async function pollClipboard() {
  if (webMode || !connected || !clipAllowed || !$('clipSync').checked) return;
  try {
    const r = await fetch('/api/clipboard?seq=' + encodeURIComponent(clipSeq || ''));
    const j = await r.json();
    const changed = j.seq !== clipSeq;
    clipSeq = j.seq;
    clipFiles = j.files || [];
    if (clipFiles.length) return; // kopyalanan dosyalar Ctrl+V'de gönderilir (metin değil)
    // Resim büyük olabilir: yalnızca bu pencere kullanılırken gider.
    if (j.image && j.image !== lastImg && imgOK && document.hasFocus()) await sendLocalImage(j.image);
    if (typeof j.text !== 'string' || j.text === '' || j.text === lastClip) return;
    // İlk bağlantıda mevcut panoyu da gönder (bağlanmadan önce kopyalanan metin yapıştırılabilsin).
    if (changed || !clipInitialSent) {
      lastClip = j.text;
      send({ t: 'clip', text: j.text });
    }
  } catch {}
  clipInitialSent = true;
}
setInterval(pollClipboard, 600);

// Resim ve tarayıcıdaki pano: view-clip.js
$('clipSync').onchange = (e) => {
  e.target.blur();
  canvas.focus();
};

// Uygulama, açık sayfa kalmayınca kapanır; bu bağlantı viewer'ı "açık" sayar.
if (!webMode) { try { new EventSource('/api/events'); } catch {} }

// ---- istatistik ----

setInterval(() => {
  if (!connected) { $('vStat').textContent = ''; $('padFps').textContent = ''; return; }
  const r = rtt == null ? '–' : Math.round(rtt) + ' ms';
  const codec = mode === 'h264' || mode === 'rtp'
    ? 'H.264' + (encoderName ? ' ' + encoderName.replace('h264_', '') : '') + (mode === 'rtp' ? L(' (video kanalı)') : '')
    : 'JPEG';
  let host = '';
  if (hostStat) {
    host = L("\nKarşı taraf: {0} kare/sn üretiyor, ekran yakalama ortalama {1} ms, ", hostStat.fps.toFixed(1), hostStat.cap.toFixed(1)) +
      L("{0}×{1}, kare gecikmesi {2} ms, yolda en fazla {3} kare", hostStat.w, hostStat.h, hostStat.rtt, hostStat.win) +
      (hostStat.br ? L(", hedef bit hızı {0} Mbps (bağlantıya göre ayarlanır).", (hostStat.br / 1e6).toFixed(1)) : '.');
  }
  const mbps = (bytes * 8 / 1e6).toFixed(1);
  const via = transportKind === 'direct' ? L('Doğrudan') : transportKind === 'tunnel' ? L('Tünel') : '';
  $('vStat').textContent = `${via ? via + ' · ' : ''}${frames} fps · ${r} · ${mbps} Mbps`;
  // Oyun kolu açıkken üst çubuk gizli: sağ üstte küçük fps göstergesi.
  const pf = $('padFps');
  pf.textContent = `${frames} fps · ${r}`;
  pf.className = 'pad-fps ' + (frames >= 50 ? 'ok' : frames >= 30 ? 'mid' : 'low');
  $('vStat').title = (transportKind === 'direct' ? L('Doğrudan bağlantı (WebRTC): görüntü iki bilgisayar arasında doğrudan akıyor.\n') : transportKind === 'tunnel' ? L('Tünel üzerinden (Cloudflare): doğrudan bağlantı kurulamadı ya da desteklenmiyor.\n') : '') +
    `${codec} · ${frames} fps · gecikme ${r} · ${mbps} Mbps${host}`;
  frames = 0;
  bytes = 0;
}, 1000);
setInterval(() => send({ t: 'ping', ts: performance.now() }), 2000);

// ---- fare ----

function pos(e) {
  const r = canvas.getBoundingClientRect();
  const x = Math.round((e.clientX - r.left) * canvas.width / r.width);
  const y = Math.round((e.clientY - r.top) * canvas.height / r.height);
  lastPos = {
    x: Math.max(0, Math.min(canvas.width - 1, x)),
    y: Math.max(0, Math.min(canvas.height - 1, y)),
  };
  return lastPos;
}

// Dokunmatik ekranda tarayıcı, dokunuştan sonra (özellikle basılı tutunca) taklit fare olayları
// üretebilir; dokunuşlar zaten ayrıca işlendiği için bunlar yok sayılır (yoksa sahte tık/sağ tık).
let lastTouch = 0;
for (const ev of ['touchstart', 'touchend', 'touchcancel']) {
  document.addEventListener(ev, () => { lastTouch = Date.now(); }, { capture: true, passive: true });
}
document.addEventListener('pointerdown', (e) => { if (e.pointerType === 'touch') lastTouch = Date.now(); }, true);
const fakeMouse = (e) => Date.now() - lastTouch < 1500 || !!(e.sourceCapabilities && e.sourceCapabilities.firesTouchEvents);

let queuedMove = null;
function flushMove() {
  if (queuedMove) send({ t: 'mm', ...queuedMove });
  queuedMove = null;
}

canvas.addEventListener('mousemove', (e) => {
  if (!connected || fakeMouse(e)) return;
  if (!queuedMove) requestAnimationFrame(flushMove);
  queuedMove = pos(e);
});

canvas.addEventListener('mousedown', (e) => {
  if (!connected) return;
  if (fakeMouse(e)) { e.preventDefault(); return; }
  e.preventDefault();
  canvas.focus();
  flushMove();
  pressedButtons.add(e.button);
  send({ t: 'mb', b: e.button, d: true, ...pos(e) });
});

window.addEventListener('mouseup', (e) => {
  if (!pressedButtons.has(e.button)) return;
  e.preventDefault();
  pressedButtons.delete(e.button);
  flushMove();
  send({ t: 'mb', b: e.button, d: false, ...pos(e) });
});

canvas.addEventListener('contextmenu', (e) => e.preventDefault());
canvas.addEventListener('auxclick', (e) => e.preventDefault());

canvas.addEventListener('wheel', (e) => {
  e.preventDefault();
  if (!connected) return;
  const k = e.deltaMode === 1 ? 40 : e.deltaMode === 2 ? 120 : 1.2;
  const dx = Math.round(e.deltaX * k), dy = Math.round(e.deltaY * k);
  if (dx || dy) send({ t: 'wh', dx, dy, ...pos(e) });
}, { passive: false });

// ---- klavye ----

function fromToolbar(e) {
  return e.target && e.target.closest && (e.target.closest('#bar') || e.target.closest('#vctl') || e.target.id === 'kb' || e.target.closest('#mbar') || e.target.closest('#inkBar') ||
    e.target.closest('#sidePanel') || e.target.closest('.callbar'));
}

window.addEventListener('keydown', (e) => {
  if (drawMode && (e.key === 'Escape' || ((e.ctrlKey || e.metaKey) && e.code === 'KeyZ'))) {
    // Çizim modunda Esc çizimi bitirir, Ctrl+Z son çizgiyi geri alır (karşıya gitmez).
    e.preventDefault();
    if (e.key === 'Escape') setDrawMode(false);
    else inkUndo();
    return;
  }
  if (!connected || fromToolbar(e) || !e.code || e.code === 'Unidentified') return;
  if (webMode && clipAllowed && !e.repeat && e.code === 'KeyV' && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey) {
    webPaste(); // tarayıcının yapıştırma olayı gelsin diye engellenmez
    return;
  }
  e.preventDefault();
  if (!webMode && e.code === 'KeyV' && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey) {
    // Panoda kopyalanmış dosya varsa V gönderilmez: dosyalar karşıya gider ve orada yapıştırılır.
    // Yoksa V (panodaki metin önce eşitlenerek) normal gönderilir.
    if (e.repeat || vPending) return;
    const ctx = vPending = { up: false };
    pasteCheck().then((files) => {
      if (files) pasteFiles(files);
      else {
        send({ t: 'k', c: L('KeyV'), d: true, ch: '' });
        if (ctx.up) send({ t: 'k', c: L('KeyV'), d: false });
        else pressedKeys.add('KeyV');
      }
      if (vPending === ctx) vPending = null;
    });
    return;
  }
  pressedKeys.add(e.code);
  send({ t: 'k', c: e.code, d: true, ch: printable(e) });
});

let vPending = null; // Ctrl+V'de pano denetleniyor
async function pasteCheck() {
  // Dosya yapıştırma pano eşitlemesinden bağımsız: panodaki dosyalar doğrudan okunur.
  let files = [];
  try {
    const j = await (await fetch('/api/clipboard?seq=' + encodeURIComponent(clipSeq || ''))).json();
    files = j.files || [];
  } catch {}
  if (!files.length) {
    try { await pollClipboard(); } catch {} // metin değiştiyse V'den önce gönderilir
    return null;
  }
  if (!filesAllowed) { toast(L('Karşı taraf dosya almayı kapatmış.')); return null; }
  return files;
}
// Kopyalanmış dosyaları karşıya gönderir; hepsi gelince karşı bilgisayar onları kendi panosuna
// koyup Ctrl+V basar (uzaktaki kişinin baktığı klasöre ya da masaüstüne kopyalanır).
async function pasteFiles(files) {
  const group = 'p' + Date.now().toString(36);
  toast(files.length === 1 ? L("Yapıştırılıyor: {0}", files[0].name) : L("{0} dosya yapıştırılıyor…", files.length));
  for (let k = 0; k < files.length; k++) {
    const f = files[k];
    const src = {
      name: f.name,
      size: f.size,
      slice: (a, b) => ({
        arrayBuffer: () => fetch(`/api/clipboard/file?i=${f.i}&off=${a}&len=${b - a}`).then((r) => {
          if (!r.ok) throw new Error('Dosya okunamadı (pano değişmiş olabilir).');
          return r.arrayBuffer();
        }),
      }),
    };
    xferQueued = files.length - k - 1;
    await sendFile(src, { paste: group, pn: files.length });
  }
  xferQueued = 0;
}

window.addEventListener('keyup', (e) => {
  if (!connected || fromToolbar(e) || !e.code || e.code === 'Unidentified') return;
  e.preventDefault();
  if (e.code === 'KeyV' && webV) { webV.up = true; return; }
  if (e.code === 'KeyV' && vPending) { vPending.up = true; return; }
  pressedKeys.delete(e.code);
  send({ t: 'k', c: e.code, d: false });
});

// Tuşun ürettiği karakter (simülasyon modunda hedef pencereye doğrudan yazılır).
// Kısayollar (Ctrl/Cmd ile) karakter sayılmaz; AltGr ile yazılan karakterler sayılır.
function printable(e) {
  if ([...e.key].length !== 1) return '';
  const altGr = e.getModifierState && e.getModifierState('AltGraph');
  if ((e.ctrlKey || e.metaKey) && !altGr) return '';
  return e.key;
}

// Pencere odağı kaybolunca (ör. Alt+Tab) basılı tuşları bırak.
function clearInputs(notify) {
  if (notify) {
    for (const c of pressedKeys) send({ t: 'k', c, d: false });
    for (const b of pressedButtons) send({ t: 'mb', b, d: false, ...lastPos });
  }
  pressedKeys.clear();
  pressedButtons.clear();
}
window.addEventListener('blur', () => clearInputs(true));

// ---- araç çubuğu ----

$('quality').onchange = (e) => {
  send({ t: 'q', v: +e.target.value });
  e.target.blur();
  canvas.focus();
};

// Gerçek boyut: görüntü ölçeklenmez. Açıkken ekran oranı seçimi geçersizdir (düğmeleri soluk).
function setNative(on) {
  $('scale').checked = on;
  canvas.classList.toggle('fit', !on);
  $('stage').classList.toggle('native', on);
  const seg = $('fillMode').nextElementSibling;
  if (seg) seg.classList.toggle('off', on);
  applyFill();
}
$('scale').onchange = (e) => {
  setNative(e.target.checked);
  e.target.blur();
  canvas.focus();
};

// Ayarlar menüsü: dışarı tıklayınca veya Esc ile kapanır.
document.addEventListener('pointerdown', (e) => {
  const d = $('vset');
  if (document.body.classList.contains('menu-open')) return;
  if (d.open && !d.contains(e.target)) d.open = false;
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && $('vset').open && document.activeElement !== canvas) $('vset').open = false;
});

$('fs').onclick = async (e) => {
  e.target.blur();
  if (document.fullscreenElement) {
    await document.exitFullscreen();
    return;
  }
  try {
    await document.documentElement.requestFullscreen();
    // Tam ekranda Win, Alt+Tab, Esc gibi tuşlar da uzak bilgisayara gider.
    if (navigator.keyboard && navigator.keyboard.lock) await navigator.keyboard.lock();
  } catch {}
  canvas.focus();
};

document.addEventListener('fullscreenchange', () => {
  const on = !!document.fullscreenElement;
  document.body.classList.toggle('fs', on);
  setLbl($('fs'), on ? L('Tam ekrandan çık') : L('Tam ekran'));
  if (!on && navigator.keyboard && navigator.keyboard.unlock) navigator.keyboard.unlock();
});

$('disc').onclick = () => {
  leave();
  window.close();
};

// ---- sesli görüşme ----

const call = new VoiceCall({
  send: (m) => send({ t: 'rtc', rtc: m }),
  onState: renderCall,
});

function renderCall(state, info) {
  const c = state === 'connecting' || state === 'active';
  if (c !== inCall) { inCall = c; applySound(); }
  const btn = $('callBtn');
  btn.classList.toggle('danger', state !== 'idle' && state !== 'error' && state !== 'incoming');
  setLbl(btn, state === 'calling' ? L('Aramayı iptal et')
    : state === 'connecting' || state === 'active' ? L('Görüşmeyi kapat')
    : L('Sesli görüşme'));
  btn.classList.toggle('hidden', state === 'incoming');
  $('muteBtn').classList.toggle('hidden', state !== 'active');
  if (state !== 'active') setLbl($('muteBtn'), L('Sessize al'));
  const bar = $('callBar');
  if (state === 'incoming') {
    $('callText').textContent = L('Karşı taraf sesli görüşme başlatmak istiyor.');
    $('callAccept').classList.remove('hidden');
    $('callReject').textContent = L('Reddet');
    bar.classList.remove('hidden');
  } else if (info && (state === 'error' || state === 'idle' || state === 'calling' || state === 'connecting')) {
    $('callText').textContent = info;
    $('callAccept').classList.add('hidden');
    $('callReject').textContent = state === 'calling' || state === 'connecting' ? L('İptal') : L('Tamam');
    bar.classList.remove('hidden');
    if (state === 'error' || state === 'idle') setTimeout(() => { if (call.state === state) bar.classList.add('hidden'); }, 6000);
  } else {
    bar.classList.add('hidden');
  }
}

$('callBtn').onclick = (e) => {
  e.target.blur();
  if (!connected) return;
  if (call.state === 'idle' || call.state === 'error') call.start();
  else call.hangup();
  canvas.focus();
};
$('muteBtn').onclick = (e) => {
  setLbl($('muteBtn'), call.toggleMute() ? L('Sesi aç') : L('Sessize al'));
  e.target.blur();
  canvas.focus();
};
$('callAccept').onclick = () => { call.accept(); canvas.focus(); };
$('callReject').onclick = () => {
  if (call.state === 'incoming') call.reject();
  else if (call.state === 'calling' || call.state === 'connecting') call.hangup();
  $('callBar').classList.add('hidden');
  canvas.focus();
};
window.addEventListener('beforeunload', () => call.hangup());

// ---- RTP görüntü (oyun modu, doğrudan bağlantı) ----
// Veri kanalı güvenilir ve sıralıdır: mobil veride tek bir kayıp paket arkasındaki bütün
// kareleri bekletir. Video kanalında tarayıcı kayıp paketi kendisi yeniden ister ve kareyi
// kendi düşük gecikmeli oynatıcısında gösterir. Gösterilen her kare RTP zaman damgasıyla
// onaylanır; karşı taraf gecikmeyi buradan ölçüp bit hızını ayarlar.
const rv = $('rv');
// Karşı tarafın günlüğüne yazılır: sorun olunca hangi sayfa/tarayıcı olduğu ve video
// alıcısının açılıp açılmadığı görünsün.
const VIEW_VER = '1797137571';
let rxState = 'yok';
function viewerInfo() {
  const ua = navigator.userAgent;
  const os = /iPhone|iPad|iPod/.test(ua) ? 'iOS' : /Android/.test(ua) ? L('Android') : /Windows/.test(ua) ? L('Windows') : /Mac OS/.test(ua) ? 'macOS' : L('diğer');
  const br = /EdgA?\/(\d+)/.exec(ua) ? 'Edge ' + /EdgA?\/(\d+)/.exec(ua)[1]
    : /CriOS\/(\d+)/.exec(ua) ? 'Chrome(iOS) ' + /CriOS\/(\d+)/.exec(ua)[1]
      : /Chrome\/(\d+)/.exec(ua) ? 'Chrome ' + /Chrome\/(\d+)/.exec(ua)[1]
        : /Version\/([\d.]+).*Safari/.exec(ua) ? 'Safari ' + /Version\/([\d.]+)/.exec(ua)[1]
          : /Firefox\/(\d+)/.exec(ua) ? 'Firefox ' + /Firefox\/(\d+)/.exec(ua)[1] : 'bilinmiyor';
  const pwa = (navigator.standalone === true || window.matchMedia(L('(display-mode: standalone)')).matches || window.matchMedia(L('(display-mode: fullscreen)')).matches) ? L(', ana ekran') : '';
  return L("{0} · {1} {2}{3} · video alıcısı: {4} · rVFC: {5}", VIEW_VER, os, br, pwa, rxState, rv.requestVideoFrameCallback ? 'var' : 'yok');
}

function addVideoReceiver(pc) {
  try {
    rxState = L('açılıyor');
    const tr = pc.addTransceiver('video', { direction: 'recvonly' });
    // Yalnızca H.264 (paketleme kipi 1); High profil önce.
    const caps = window.RTCRtpReceiver && RTCRtpReceiver.getCapabilities && RTCRtpReceiver.getCapabilities('video');
    if (caps && tr.setCodecPreferences) {
      const h = caps.codecs.filter((c) => /h264/i.test(c.mimeType) && /packetization-mode=1/.test(c.sdpFmtpLine || ''));
      const rank = (c) => (/profile-level-id=64/i.test(c.sdpFmtpLine || '') ? 0 : /profile-level-id=4d/i.test(c.sdpFmtpLine || '') ? 1 : 2);
      h.sort((a, b) => rank(a) - rank(b));
      if (h.length) tr.setCodecPreferences(h);
    }
    // Oynatıcı tamponu olabildiğince küçük: gecikme kareleri biriktirmeye değil göstermeye.
    try { tr.receiver.jitterBufferTarget = 0; } catch {}
    try { tr.receiver.playoutDelayHint = 0; } catch {}
    // Bilgisayarın sesi (oyun modunda gelir).
    try { pc.addTransceiver('audio', { direction: 'recvonly' }); } catch {}
    pc.ontrack = (e) => {
      if (e.track.kind === 'audio') {
        ra.srcObject = new MediaStream([e.track]);
        playSound();
        return;
      }
      rv.srcObject = (e.streams && e.streams[0]) || new MediaStream([e.track]);
      rv.play().catch(() => {});
    };
    rxState = L('açık');
  } catch (e) {
    rxState = 'hata: ' + ((e && (e.name + ' ' + e.message)) || e);
    console.log('video alıcısı açılamadı:', e && e.message);
  }
}
// Ses: telefon tarayıcıları sesi yalnızca bir dokunuştan sonra çaldırır; ilk dokunuşta başlatılır.
const ra = $('ra');
let soundOn = true;
try { soundOn = localStorage.getItem('snd') !== '0'; } catch {}
$('sndSw').checked = soundOn;
ra.muted = !soundOn;
function playSound() {
  if (soundOn && ra.srcObject && ra.paused) ra.play().catch(() => {});
}
// Sesli görüşme sürerken bilgisayarın sesi gelmez: görüşmedeki sesler bilgisayarda çalar,
// geri gelirse herkes kendi sesini yankı olarak duyar (inCall en üstte tanımlı).
function applySound() {
  ra.muted = !soundOn || inCall;
  send({ t: 'snd', on: soundOn && !inCall }); // kapalıyken karşı taraf hiç göndermez
}
function setSound(on, announce) {
  soundOn = on;
  try { localStorage.setItem('snd', soundOn ? '1' : '0'); } catch {}
  $('sndSw').checked = soundOn;
  document.body.classList.toggle('snd-muted', !soundOn);
  applySound();
  playSound();
  if (announce) toast(soundOn ? L('Bilgisayarın sesi açık') : L('Bilgisayarın sesi kapalı'));
}
$('sndSw').onchange = (e) => setSound(e.target.checked, false);
$('sndBar').onclick = () => setSound(!soundOn, true);
document.body.classList.toggle('snd-muted', !soundOn);
document.addEventListener('pointerdown', playSound, true);
document.addEventListener('keydown', playSound, true);

function setRTPView(on) {
  rv.classList.toggle('hidden', !on);
  document.body.classList.toggle('rtp-on', on); // ses düğmesi: ses yalnızca video kanalıyla (doğrudan bağlantı) gelir
  if (on) rv.play().catch(() => {});
}
let rvLast = 0;
function onRVFrame(now, meta) {
  if (mode === 'rtp') {
    const n = (meta.presentedFrames || 0) - rvLast;
    rvLast = meta.presentedFrames || 0;
    frames += Math.max(1, Math.min(n, 10));
    send({ t: 'vack', ts: meta.rtpTimestamp || 0 });
  }
  rv.requestVideoFrameCallback(onRVFrame);
}
if (rv.requestVideoFrameCallback) rv.requestVideoFrameCallback(onRVFrame);

// ---- dokunmatik ekran (telefon / tablet) ----
//   dokun = sol tık · iki kez hızlı dokun = çift tık · basılı tut ya da iki parmakla dokun = sağ tık
//   tek parmakla sürükle = sürükle-bırak
//   iki parmakla kaydır = fare tekerleği, yatay da (yakınlaştırılmışsa görüntüyü gezdirir)
//   iki parmakla sıkıştır = yakınlaştır / uzaklaştır

const touchUI = window.matchMedia(L('(pointer: coarse)')).matches || 'ontouchstart' in window;
if (touchUI) document.body.classList.add('touch');
if (!document.fullscreenEnabled) $('fs').classList.add('hidden');

const tp = new Map(); // dokunan parmaklar: pointerId -> {x, y}
let gesture = null;   // {mode: 'pending'|'drag'|'two'|'done', ...}
const zoom = { s: 1, tx: 0, ty: 0 };

// zoomBase, tuvalin dönüşümsüz hâlde sahne içindeki yeri ve boyu.
function zoomBase() {
  const st = $('stage'), inner = canvas.offsetParent === st;
  return {
    x: canvas.offsetLeft - (inner ? 0 : st.offsetLeft), y: canvas.offsetTop - (inner ? 0 : st.offsetTop),
    w: canvas.offsetWidth, h: canvas.offsetHeight, W: st.clientWidth, H: st.clientHeight,
  };
}
// Görüntü kenarından öteye kaydırılamaz: sahneden büyükse kenarda boşluk kalmaz, küçükse ortalanır.
function clampPan(v, base, size, room) {
  return size <= room ? (room - size) / 2 - base : Math.max(room - size - base, Math.min(-base, v));
}
function applyZoom() {
  if (zoom.s <= 1.01) { zoom.s = 1; zoom.tx = 0; zoom.ty = 0; } else {
    const b = zoomBase();
    zoom.tx = clampPan(zoom.tx, b.x, b.w * zoom.s, b.W);
    zoom.ty = clampPan(zoom.ty, b.y, b.h * zoom.s, b.H);
  }
  canvas.style.transformOrigin = '0 0';
  canvas.style.transform = zoom.s === 1 ? '' : `translate(${zoom.tx}px, ${zoom.ty}px) scale(${zoom.s})`;
  $('zoomReset').classList.toggle('hidden', zoom.s === 1);
}

// Çift tık: işletim sistemi iki tıkı ancak birkaç piksel yakınsa çift tık sayar; parmak ikinci
// dokunuşta hep biraz kayar. Hızlı ve yakın ikinci dokunuş ilkinin tam noktasına gönderilir.
const DBL_MS = 450, DBL_PX = 40, HOLD_MS = 500;
let lastTap = null; // { t, x, y (ekran), p (karşı bilgisayardaki nokta) }
const nearLastTap = (x, y) => !!lastTap && Date.now() - lastTap.t < DBL_MS && Math.hypot(x - lastTap.x, y - lastTap.y) < DBL_PX;

// Basılı tutma = sağ tık. Parmak kalkmadan gönderilir; dokunulan yerde halka görünür.
function holdFire() {
  if (!gesture || gesture.mode !== 'pending' || !connected) return;
  gesture.mode = 'done';
  tap(gesture.startEv, 2);
  if (navigator.vibrate) navigator.vibrate(18);
  const r = document.createElement('i');
  r.className = 'hold-ring';
  r.style.left = gesture.sx + 'px';
  r.style.top = gesture.sy + 'px';
  r.onanimationend = () => r.remove();
  document.body.appendChild(r);
}

function tap(e, button) {
  let p = { ...pos(e) };
  if (button === 0) {
    if (nearLastTap(e.clientX, e.clientY)) p = lastPos = lastTap.p;
    lastTap = { t: Date.now(), x: e.clientX, y: e.clientY, p };
  } else lastTap = null;
  send({ t: 'mm', ...p });
  send({ t: 'mb', b: button, d: true, ...p });
  send({ t: 'mb', b: button, d: false, caret: button === 0, ...p });
}

function twoState() {
  const [a, b] = [...tp.values()];
  return { d: Math.hypot(a.x - b.x, a.y - b.y) || 1, mx: (a.x + b.x) / 2, my: (a.y + b.y) / 2 };
}

canvas.addEventListener('pointerdown', (e) => {
  if (e.pointerType !== 'touch') return;
  e.preventDefault();
  tp.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (tp.size === 1) {
    gesture = {
      mode: 'pending', sx: e.clientX, sy: e.clientY, startEv: { clientX: e.clientX, clientY: e.clientY },
      slop: nearLastTap(e.clientX, e.clientY) ? 20 : 10, // çift tıkın ikinci dokunuşu kolayca sürüklemeye dönmesin
      hold: setTimeout(holdFire, HOLD_MS),
    };
  } else if (tp.size === 2) {
    if (gesture) clearTimeout(gesture.hold);
    if (gesture && gesture.mode === 'drag') send({ t: 'mb', b: 0, d: false, ...lastPos });
    const t = twoState();
    gesture = {
      mode: 'two', d0: t.d, mx: t.mx, my: t.my, s0: zoom.s, tx0: zoom.tx, ty0: zoom.ty, mx0: t.mx, my0: t.my,
      pinching: false, wheelAcc: 0, wheelX: 0, t0: Date.now(), moved: false,
      // İki parmakla dokunma = sağ tık: ilk parmağın değdiği yer
      tapEv: gesture && gesture.mode === 'pending' ? gesture.startEv : { clientX: t.mx, clientY: t.my },
    };
  }
}, { passive: false });

canvas.addEventListener('pointermove', (e) => {
  if (e.pointerType !== 'touch' || !tp.has(e.pointerId)) return;
  e.preventDefault();
  tp.set(e.pointerId, { x: e.clientX, y: e.clientY });
  if (!gesture || !connected) return;
  if (gesture.mode === 'pending' && Math.hypot(e.clientX - gesture.sx, e.clientY - gesture.sy) > gesture.slop) {
    clearTimeout(gesture.hold);
    gesture.mode = 'drag';
    const p = pos(gesture.startEv);
    send({ t: 'mm', ...p });
    send({ t: 'mb', b: 0, d: true, ...p });
  }
  if (gesture.mode === 'drag') {
    if (!queuedMove) requestAnimationFrame(flushMove);
    queuedMove = pos(e);
    return;
  }
  if (gesture.mode === 'two' && tp.size === 2) {
    const t = twoState();
    if (!gesture.moved && Math.hypot(t.mx - gesture.mx0, t.my - gesture.my0) > 12) gesture.moved = true;
    // Yakınlaştırma için mesafe hem oranca hem piksel olarak değişmeli: parmak olayları tek tek
    // gelir, yan yana iki parmakla kaydırmak bir an açılma gibi görünür. Kaydırma başladıysa
    // (yön kilitli) çok daha belirgin bir açılma gerekir.
    const diff = Math.abs(t.d - gesture.d0), rel = diff / gesture.d0;
    if (!gesture.pinching && (gesture.axis ? rel > 0.3 && diff > 70 : rel > 0.08 && diff > 24)) {
      // Buradan başla: görüntü sıçramasın.
      Object.assign(gesture, { pinching: true, moved: true, d0: t.d, mx0: t.mx, my0: t.my, s0: zoom.s, tx0: zoom.tx, ty0: zoom.ty });
    }
    const dx = t.mx - gesture.mx, dy = t.my - gesture.my;
    gesture.mx = t.mx;
    gesture.my = t.my;
    if (gesture.pinching) {
      // Yakınlaştır: iki parmağın ortası ekranda aynı noktada kalsın.
      const r = $('stage').getBoundingClientRect(), b = zoomBase();
      const s = Math.max(1, Math.min(5, gesture.s0 * t.d / gesture.d0));
      const cx = gesture.mx0 - r.left - b.x, cy = gesture.my0 - r.top - b.y;
      zoom.s = s;
      zoom.tx = cx - (cx - gesture.tx0) / gesture.s0 * s + (t.mx - gesture.mx0);
      zoom.ty = cy - (cy - gesture.ty0) / gesture.s0 * s + (t.my - gesture.my0);
      applyZoom();
    } else if (gesture.moved) {
      // İlk belirgin yöne kilitlenir: aşağı kaydırırken görüntü ya da sayfa yana oynamasın.
      // Yakınlaştırılmışken çapraz hareket serbest gezdirir.
      if (!gesture.axis) {
        const ax = Math.abs(t.mx - gesture.mx0), ay = Math.abs(t.my - gesture.my0);
        gesture.axis = zoom.s > 1 && Math.max(ax, ay) < 2 * Math.min(ax, ay) ? 'xy' : ax > ay * 1.5 ? 'x' : 'y';
      }
      let mx = gesture.axis === 'y' ? 0 : dx, my = gesture.axis === 'x' ? 0 : dy;
      if (zoom.s > 1) {
        // Önce görüntü gezdirilir; kenara gelince kalan hareket karşıdaki sayfayı kaydırır.
        const px = zoom.tx, py = zoom.ty;
        zoom.tx += mx;
        zoom.ty += my;
        applyZoom();
        mx -= zoom.tx - px;
        my -= zoom.ty - py;
        if (gesture.axis === 'xy') mx = my = 0;
      }
      // Kaydır: parmaklar yukarı = içerik aşağı kayar (telefondaki gibi).
      gesture.wheelX -= mx * 3;
      gesture.wheelAcc -= my * 3;
      if (Math.abs(gesture.wheelAcc) >= 30 || Math.abs(gesture.wheelX) >= 30) {
        send({ t: 'wh', dx: Math.round(gesture.wheelX), dy: Math.round(gesture.wheelAcc), ...pos({ clientX: t.mx, clientY: t.my }) });
        gesture.wheelAcc = gesture.wheelX = 0;
      }
    }
  }
}, { passive: false });

function touchEnd(e) {
  if (e.pointerType !== 'touch' || !tp.has(e.pointerId)) return;
  e.preventDefault();
  tp.delete(e.pointerId);
  if (!gesture) return;
  clearTimeout(gesture.hold);
  if (gesture.mode === 'pending' && tp.size === 0 && connected && e.type === 'pointerup') {
    tap(e, 0);
    expectCaret();
  } else if (gesture.mode === 'two' && !gesture.moved && Date.now() - gesture.t0 < 400 && connected && e.type === 'pointerup') {
    tap(gesture.tapEv, 2); // iki parmakla dokunma = sağ tık
    if (navigator.vibrate) navigator.vibrate(12);
  } else if (gesture.mode === 'drag' && tp.size === 0) {
    flushMove();
    send({ t: 'mb', b: 0, d: false, ...pos(e) });
  }
  if (gesture.pinching && zoom.s > 1 && zoom.s < 1.1) { zoom.s = 1; applyZoom(); } // az kalmışsa tam sığdır
  if (tp.size === 0) gesture = null;
  else if (gesture.mode === 'two') gesture.mode = 'done'; // bir parmak kaldı: yeni hareket başlatma
}
canvas.addEventListener('pointerup', touchEnd, { passive: false });
canvas.addEventListener('pointercancel', touchEnd, { passive: false });

$('zoomReset').onclick = () => { zoom.s = 1; applyZoom(); };

// Yazı alanına dokununca klavye: karşı bilgisayar dokunuştan sonra imlecin bir yazı alanında
// olup olmadığını bildirir ("caret"). Tarayıcı izin veriyorsa (Android) klavye kendiliğinden
// açılır; iPhone klavyeyi yalnızca dokunuş anında açtırdığı için orada düğme kullanılır.
let caretWait = 0;
function expectCaret() { caretWait = Date.now(); }
function onCaret(on) {
  if (!touchUI || !on || Date.now() - caretWait > 1500) return;
  caretWait = 0;
  if (document.activeElement !== kb) openKeyboard();
}

// ---- telefon klavyesi ----
// Gizli giriş kutusu odaklanınca telefon klavyesi açılır. Kutudaki değişiklik farkı
// gönderilir: eklenen metin "txt", silinen her karakter Backspace, satır sonu Enter.
// (Android klavyeleri tuş kodu göndermediği için tuş olaylarına güvenilmez.)
const kb = $('kb');
let kbLast = '';
let composing = false;

function sendKey(code) {
  send({ t: 'k', c: code, d: true });
  send({ t: 'k', c: code, d: false });
}

function kbSync() {
  const v = kb.value;
  let p = 0;
  while (p < v.length && p < kbLast.length && v[p] === kbLast[p]) p++;
  for (let i = kbLast.length - p; i > 0; i--) sendKey('Backspace');
  const added = v.slice(p);
  if (added) {
    const parts = added.split('\n');
    parts.forEach((part, i) => {
      if (part) send({ t: 'txt', text: part });
      if (i < parts.length - 1) sendKey('Enter');
    });
  }
  kbLast = v;
  if (!composing && v.length > 200) { kb.value = ''; kbLast = ''; }
}

kb.addEventListener('compositionstart', () => { composing = true; });
kb.addEventListener('compositionend', () => { composing = false; kbSync(); });
kb.addEventListener('input', () => { if (connected) kbSync(); else { kb.value = ''; kbLast = ''; } });
kb.addEventListener('keydown', (e) => {
  // Boş kutuda silme tuşu "input" üretmez: doğrudan gönder.
  if (e.key === 'Backspace' && kb.value === '') { e.preventDefault(); sendKey('Backspace'); }
  else if (e.key === 'Enter' && !composing) { e.preventDefault(); sendKey('Enter'); }
  else if (e.key === 'Tab') { e.preventDefault(); sendKey('Tab'); }
  else if (e.key.startsWith('Arrow') || e.key === 'Escape') { e.preventDefault(); sendKey(e.code || e.key); }
});
kb.addEventListener('blur', () => document.body.classList.remove('kb-open'));
function openKeyboard() {
  kb.value = '';
  kbLast = '';
  document.body.classList.add('kb-open');
  kb.focus();
  try { if (navigator.virtualKeyboard) navigator.virtualKeyboard.show(); } catch {}
}
kb.addEventListener('focus', () => $('kbBtn').classList.add('on'));
kb.addEventListener('blur', () => $('kbBtn').classList.remove('on'));
// Düğmeye basınca odak kutudan gitmesin (yoksa klavye kapanıp yeniden açılır).
$('kbBtn').addEventListener('pointerdown', (e) => e.preventDefault());
$('kbBtn').onclick = () => {
  if (document.activeElement === kb) { kb.blur(); return; }
  openKeyboard();
};

// ---- ayarların bölümleri ----
function setTab(name) {
  for (const b of document.querySelectorAll('.vtabs [data-tab]')) {
    const on = b.dataset.tab === name;
    b.classList.toggle('on', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
    $('vt-' + b.dataset.tab).hidden = !on;
  }
}
for (const b of document.querySelectorAll('.vtabs [data-tab]')) b.onclick = () => setTab(b.dataset.tab);
setTab('img');

// ---- dar ekran menüsü (alttan açılan sayfa) ----
function setMenu(open) {
  document.body.classList.toggle('menu-open', open);
  if (open) $('vset').open = true;
}
$('menuBtn').onclick = () => setMenu(!document.body.classList.contains('menu-open'));
$('menuBtn2').onclick = () => setMenu(!document.body.classList.contains('menu-open'));
$('sheetBg').onclick = () => setMenu(false);
$('menuClose').onclick = () => setMenu(false);

// ---- ekran oranı: kenarlardaki siyah boşluklar ----
// Telefonun ekranı (ör. 19,5:9) karşı ekrandan (16:9) uzunsa "Sığdır" yanlarda siyah boşluk
// bırakır. "Doldur" görüntüyü boşluk kalmayacak kadar büyütüp taşan kenarı kırpar, "Uzat"
// görüntüyü ekrana gerer. Dokunma/tıklama konumu tuvalin ekrandaki gerçek yerinden hesaplanır.
const FILL_NAMES = { fit: L('Sığdır'), cover: L('Doldur (kenarı kırp)'), stretch: L('Uzat') };
let fillMode = 'fit';
try { fillMode = FILL_NAMES[localStorage.getItem('fill')] ? localStorage.getItem('fill') : 'fit'; } catch {}
$('fillMode').value = fillMode;

function applyFill() {
  const st = $('stage');
  const W = st.clientWidth, H = st.clientHeight;
  const cw = canvas.width, ch = canvas.height;
  const fit = canvas.classList.contains('fit');
  const on = fit && fillMode !== 'fit' && cw > 0 && W > 0;
  st.classList.toggle('filling', on);
  if (!on) {
    // Sığdır: oran korunarak pencereye sığar, görüntü pencereden küçükse büyütülür (720p gelen
    // görüntü 1080p pencerede ortada küçük kalmasın).
    if (fit && cw > 0 && W > 0 && H > 0) {
      const k = Math.min(W / cw, H / ch);
      canvas.style.width = Math.floor(cw * k) + 'px';
      canvas.style.height = Math.floor(ch * k) + 'px';
    } else canvas.style.width = canvas.style.height = '';
    return;
  }
  if (fillMode === 'stretch') {
    canvas.style.width = W + 'px';
    canvas.style.height = H + 'px';
  } else {
    const k = Math.max(W / cw, H / ch);
    canvas.style.width = Math.round(cw * k) + 'px';
    canvas.style.height = Math.round(ch * k) + 'px';
  }
}
function setFill(mode, announce) {
  fillMode = mode;
  $('fillMode').value = mode;
  try { localStorage.setItem('fill', mode); } catch {}
  // Oran seçmek gerçek boyutu kapatır: yoksa Doldur / Sığdır hiçbir şey yapmıyor, küçük gelen
  // görüntünün (Hızlı: 720p) çevresi siyah kalıyordu.
  setNative(false);
  if (announce) toast(L('Ekran oranı: ') + FILL_NAMES[mode]);
}
function cycleFill() { setFill({ fit: 'cover', cover: 'stretch', stretch: 'fit' }[fillMode], true); }
// Dil: bu tarayıcıda saklanır; değişince sayfa yenilenir (bağlıysa yeniden şifre sorulur).
try { $('langSel').value = localStorage.getItem('lang') || ''; } catch {}
$('langSel').onchange = (e) => {
  try { if (e.target.value) localStorage.setItem('lang', e.target.value); else localStorage.removeItem('lang'); } catch {}
  location.reload();
};
$('fillMode').onchange = (e) => { setFill(e.target.value, false); e.target.blur(); };
if (window.ResizeObserver) new ResizeObserver(applyFill).observe($('stage'));
window.addEventListener('resize', applyFill);
// Telefon dönünce / boyut değişince yakınlaştırılmış görüntü yine sınırlar içinde kalsın.
if (window.ResizeObserver) {
  const zo = new ResizeObserver(() => { if (zoom.s > 1) applyZoom(); });
  zo.observe(canvas);
  zo.observe($('stage'));
}

// ---- iOS / dokunmatik: yakınlaştırma ve basılı tutma ----
// iOS'ta sıkıştırma ve çift dokunma sayfanın kendisini büyütür (viewport ayarını yok sayar);
// görüntüdeki yakınlaştırma uygulamanın kendi hareketi olduğundan sayfa hareketleri kapatılır.
for (const ev of ['gesturestart', 'gesturechange', 'gestureend']) {
  document.addEventListener(ev, (e) => e.preventDefault(), { passive: false });
}
// Basılı tutunca tarayıcı menüsü ("sağ tık" menüsü) ve metin seçimi çıkmasın.
if (touchUI) {
  const editable = (t) => t && t.closest && t.closest('input, textarea, .chat-list');
  document.addEventListener('contextmenu', (e) => { if (!editable(e.target)) e.preventDefault(); });
  document.addEventListener('selectstart', (e) => { if (!editable(e.target)) e.preventDefault(); });
}
// iOS'ta büyüteç / seçim balonu yalnızca touchstart engellenince tamamen kapanır. Ekran ve oyun
// kolu yalnızca pointer olaylarıyla çalıştığı için bu güvenli (düğmelerde yapılmaz: tıklamayı keser).
for (const el of [canvas, $('gpad')]) {
  el.addEventListener('touchstart', (e) => { if (e.cancelable) e.preventDefault(); }, { passive: false });
}

// ---- uygulama olarak yükle (PWA) ----
// iOS'ta tarayıcı tam ekran yapamaz; ana ekrana eklenen sayfa ise çubuksuz, tam ekran açılır.
const isIOS = /iP(hone|ad|od)/.test(navigator.userAgent) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
const standalone = navigator.standalone === true ||
  window.matchMedia(L('(display-mode: standalone)')).matches || window.matchMedia(L('(display-mode: fullscreen)')).matches;
let installEvt = null;
window.addEventListener('beforeinstallprompt', (e) => {
  e.preventDefault();
  installEvt = e;
  $('installBtn').classList.remove('hidden');
});
window.addEventListener('appinstalled', () => { installEvt = null; $('installBtn').classList.add('hidden'); });
if (webMode && isIOS && !standalone) $('installBtn').classList.remove('hidden');
function iosInstallHint() {
  toast(L('Tam ekran için: Safari\'de Paylaş düğmesi (kare ve yukarı ok) → "Ana Ekrana Ekle". ') +
    L('Ana ekrandaki Meetdesk simgesinden açınca tarayıcı çubukları olmadan tam ekran açılır.'), 9000);
}
$('installBtn').onclick = async () => {
  setMenu(false);
  if (installEvt) {
    installEvt.prompt();
    try { await installEvt.userChoice; } catch {}
    installEvt = null;
    $('installBtn').classList.add('hidden');
  } else if (isIOS) iosInstallHint();
};

// ---- toplantı: bağlı kişiler ----

let mySid = null;
function renderPeople(list, me) {
  mySid = me;
  const b = $('people');
  b.classList.toggle('hidden', list.length < 2);
  b.textContent = L("{0} kişi", list.length);
  b.title = L('Bu bilgisayara bağlı olanlar:\n') + list.map((p) => (p.id === me ? p.name + ' (sen)' : p.name)).join('\n');
}

// =====================================================================
// Toplantı: katılımcılar, sohbet, işaret, dosya, gizlilik, sunum, ekran paylaşımı
// =====================================================================

function setLbl(btn, text) {
  const l = btn.querySelector('.lbl');
  if (l) l.textContent = text; else btn.textContent = text;
  btn.title = text;
}

let people = [];
let filesAllowed = true;
let speakingIds = new Set(); // sesli görüşmede konuşanlar (0: karşı bilgisayarın başındaki kişi)
function myColor() {
  const me = people.find((p) => p.id === mySid);
  return (me && me.color) || '#3b9eff';
}

// renderPeople (yukarıdaki) yerine: yan paneldeki katılımcı listesi + sayaç
const _renderPeopleBase = renderPeople;
renderPeople = function (list, me) {
  _renderPeopleBase(list, me);
  people = list;
  $('sideCount').textContent = list.length > 1 ? L("· {0} kişi", list.length) : '';
  const ul = $('vPeople');
  ul.innerHTML = '';
  // Karşı bilgisayarın başındaki kişi (sohbet ve sesli görüşmede o da var)
  const hostRow = [{ id: 0, name: L('Bilgisayarın başındaki kişi'), color: '#f5f5f7', host: true }];
  for (const p of hostRow.concat(list)) {
    const li = document.createElement('li');
    li.dataset.id = p.id;
    const av = document.createElement('span');
    av.className = L('avatar sm');
    av.style.setProperty('--c', p.color || '#777b84');
    av.textContent = p.host ? '' : (p.name || '?').trim().split(/\s+/).map((w) => w[0]).slice(0, 2).join('').toUpperCase();
    if (p.host) av.classList.add('host');
    if (speakingIds.has(p.id)) av.classList.add('speaking');
    const nm = document.createElement('span');
    nm.className = 'vp-name';
    nm.textContent = p.name + (p.id === me ? ' (sen)' : '');
    const st = document.createElement('span');
    st.className = 'vp-meta';
    st.textContent = p.host ? L('ev sahibi') : p.control ? 'kontrol' : 'izliyor';
    li.append(av, nm, st);
    ul.appendChild(li);
  }
  // Benim rengim: çizim varsayılanı
  const mine = list.find((p) => p.id === me);
  if (mine && mine.color && !colorPicked) {
    inkCol = mine.color;
    for (const x of document.querySelectorAll('#inkBar [data-col]')) x.classList.toggle('on', x.dataset.col === inkCol);
  }
};
// ---- yan panel ve sohbet ----
let unread = 0;
function setSide(open) {
  $('sidePanel').classList.toggle('hidden', !open);
  document.body.classList.toggle('side-open', open);
  $('chatBtn').classList.toggle('on', open);
  if (open) {
    unread = 0;
    $('chatBadge').classList.add('hidden');
    setMenu(false);
    if (!touchUI) setTimeout(() => $('vChatInput').focus(), 0);
    $('vChat').scrollTop = $('vChat').scrollHeight;
  } else {
    canvas.focus();
  }
}
$('chatBtn').onclick = (e) => { e.currentTarget.blur(); setSide($('sidePanel').classList.contains('hidden')); };
$('sideClose').onclick = () => setSide(false);

let lastChat = null;
const pageOpenedAt = Date.now();
function onChat(m) {
  const box = $('vChat');
  const empty = box.querySelector('.chat-empty');
  if (empty) empty.remove();
  const row = document.createElement('div');
  row.className = 'msg' + (m.id === mySid ? ' mine' : '');
  if (!lastChat || lastChat.id !== m.id || m.ts - lastChat.ts > 120000) {
    const head = document.createElement('div');
    head.className = 'msg-head';
    const dot = document.createElement('span');
    dot.className = 'msg-dot';
    dot.style.background = m.c;
    const b = document.createElement('b');
    b.textContent = m.id === mySid ? m.n + ' (sen)' : m.n;
    const t = document.createElement('span');
    t.className = 'msg-time';
    t.textContent = new Date(m.ts).toLocaleTimeString('tr-TR', { hour: '2-digit', minute: '2-digit' });
    head.append(dot, b, t);
    row.appendChild(head);
  }
  const tx = document.createElement('div');
  tx.className = 'msg-text';
  tx.textContent = m.text;
  tx.translate = false; // kullanıcının yazdığı: arayüz çevirisi dokunmaz
  row.appendChild(tx);
  if (m.id !== mySid) ChatTr.apply(tx, m.text);
  box.appendChild(row);
  box.scrollTop = box.scrollHeight;
  lastChat = m;
  // Bağlanmadan önce yazılmış (geçmiş) mesajlar için bildirim yok.
  if ($('sidePanel').classList.contains('hidden') && m.id !== mySid && m.ts > pageOpenedAt) {
    unread++;
    $('chatBadge').textContent = unread > 9 ? '9+' : unread;
    $('chatBadge').classList.remove('hidden');
    toast(`${m.n}: ${m.text.slice(0, 80)}`);
  }
}
(function chatEmpty() {
  const d = document.createElement('div');
  d.className = 'chat-empty';
  d.textContent = L('Yazdığın mesajı bağlı herkes ve karşı bilgisayardaki kişi görür.');
  $('vChat').appendChild(d);
})();
$('vChatForm').onsubmit = (e) => {
  e.preventDefault();
  const text = $('vChatInput').value.trim();
  if (!text || !connected) return;
  send({ t: 'chat', text });
  $('vChatInput').value = '';
};

// ---- gizlilik, sunum takibi, ekran paylaşımı ----
let following = null; // monitörünü takip ettiğimiz kişi
let presenting = false; // ekranımı toplantıya açtım
let stageWanted = null; // {id, pw, n}
const isStageWindow = () => !!(window.__conn && window.__conn.stage);

function onMeeting(m) {
  switch (m.t) {
    case 'privacy':
      $('privSw').checked = !!m.on;
      if (!m.on) privMine = false;
      $('privBadge').classList.toggle('hidden', !m.on);
      if (m.n) toast(m.on ? L("{0} gizlilik modunu açtı", m.n) : L('Gizlilik modu kapandı'));
      break;
    case 'follow':
      if (!m.on) {
        if (following && (!m.id || following.id === m.id)) following = null;
        if (m.id === mySid) $('followSw').checked = false;
      } else if (m.id === mySid) {
        following = null;
        $('followSw').checked = true;
      } else {
        following = { id: m.id, n: m.n };
        $('followSw').checked = false;
      }
      $('followBadge').classList.toggle('hidden', !following);
      $('followBadge').textContent = following ? `${following.n} sunuyor` : '';
      $('followBadge').title = following ? L("{0} monitör değiştirince sen de o monitörü görürsün.", following.n) : '';
      break;
    case 'stage':
      onStage(m);
      break;
    case 'askpresent':
      if (webMode) { toast(L("{0} ekranını göstermeni istiyor (uygulamada çalışır)", m.n || L('Toplantı sahibi'))); break; }
      $('askText').textContent = L("{0} ekranını herkese göstermeni istiyor.", m.n || L('Toplantı sahibi'));
      $('askBar').classList.remove('hidden');
      break;
  }
}

let privMine = false; // gizlilik modunu bu sayfa açtı
$('privSw').onchange = (e) => { privMine = e.target.checked; send({ t: 'privacy', on: e.target.checked }); };
$('followSw').onchange = (e) => { send({ t: 'follow', on: e.target.checked }); };

async function setPresent(on) {
  if (on) {
    try {
      const r = await fetch('/api/meeting/present', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"on":true}' });
      if (!r.ok) throw new Error((await r.text()).trim());
      const j = await r.json();
      send({ t: 'present', id: j.id, pw: j.pw });
      presenting = true;
      toast(L('Ekranın toplantıdakilere açıldı'));
    } catch (err) { toast(err.message || L('Ekran paylaşılamadı')); return; }
  } else {
    send({ t: 'present', id: '' });
    fetch('/api/meeting/present', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"on":false}' }).catch(() => {});
    presenting = false;
    toast(L('Ekran paylaşımı bitti'));
  }
  $('presentBtn').textContent = presenting ? L('Paylaşımı bitir') : L('Göster');
  $('presentBtn').classList.toggle('danger', presenting);
}
$('presentBtn').onclick = () => setPresent(!presenting);
$('askYes').onclick = () => { $('askBar').classList.add('hidden'); setPresent(true); };
$('askNo').onclick = () => $('askBar').classList.add('hidden');
window.addEventListener('beforeunload', () => { if (presenting) setPresent(false); });

// Ekran paylaşımı: başka biri kendi bilgisayarını toplantıya açtı. Uygulamada o bilgisayar ayrı
// bir pencerede (yalnızca izleme) açılır; paylaşım bitince kapanır.
const bc = (() => { try { return new BroadcastChannel('meetdesk'); } catch { return null; } })();
function onStage(m) {
  if (!m.id) {
    if (stageWanted && bc) bc.postMessage({ type: 'stage-end', id: stageWanted.id });
    stageWanted = null;
    $('stageBar').classList.add('hidden');
    return;
  }
  stageWanted = { id: m.id, pw: m.pw, n: m.n };
  $('stageText').textContent = L("{0} ekranını toplantıdakilere gösteriyor.", m.n);
  $('stageBar').classList.remove('hidden');
  $('stageBtn').classList.toggle('hidden', webMode);
  if (webMode) { $('stageText').textContent += L(' (İzlemek için Meetdesk uygulaması gerekir.)'); return; }
  openStage();
}
function openStage() {
  if (!stageWanted) return;
  fetch('/api/viewer/open', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id: stageWanted.id, pw: stageWanted.pw, name: myName(), label: `${stageWanted.n} · sunum`, stage: true }),
  }).catch(() => {});
}
$('stageBtn').onclick = openStage;
function myName() {
  const me = people.find((p) => p.id === mySid);
  return me ? me.name : '';
}
if (bc) {
  bc.onmessage = (e) => {
    const d = e.data || {};
    if (d.type === 'stage-end' && isStageWindow() && window.__conn.id === d.id) {
      leave();
      window.close();
    }
  };
}

// Sohbet çevirisi (anahtarsız Google ya da tarayıcının kendi çeviricisi; tercih bu tarayıcıda saklanır).
$('vChatTr').checked = ChatTr.enabled();
$('vChatTr').onchange = (e) => ChatTr.setEnabled(e.target.checked);
