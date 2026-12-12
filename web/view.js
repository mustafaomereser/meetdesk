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

function showOverlay(text, isErr) {
  overlay.textContent = text;
  overlay.classList.toggle('err', !!isErr);
  overlay.classList.remove('hidden');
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

(async () => {
  if (webMode) { showWebLogin(); return; }
  let conn = null;
  const key = new URLSearchParams(location.search).get('k');
  if (key) {
    // Uygulamanın açtığı pencere: bilgiler tek kullanımlık anahtarla bir kez alınır.
    try {
      const r = await fetch('/api/viewer/take?k=' + encodeURIComponent(key));
      if (r.ok) conn = await r.json();
    } catch {}
    history.replaceState(null, '', 'view.html');
  } else {
    conn = takeConnection();
  }
  if (conn) { window.__conn = conn; if (conn.stage) document.body.classList.add('stage-view'); connect(conn); }
  else showOverlay('Bağlantı bilgisi bulunamadı. Bu pencereyi ana pencereden açmalısın.', true);
})();

function showWebLogin(err) {
  overlay.classList.add('hidden');
  document.body.classList.add('login');
  $('webLogin').classList.remove('hidden');
  $('wlErr').textContent = err || '';
  try { $('wlName').value = $('wlName').value || localStorage.getItem('name') || ''; } catch {}
  setTimeout(() => $('wlPw').focus(), 0);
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

const isHubId = (id) => /^\d{9}$/.test(id) || /^[a-z][a-z0-9-]{2,22}[a-z0-9]$/.test(id);

async function connect({ id, pw, name, label }) {
  label = label || id;
  document.title = label + ' · Meetdesk';
  if (window.rdSetTitle) window.rdSetTitle(document.title);
  $('vTitle').textContent = label;

  if (!webMode || hubMode) {
    showOverlay('Bağlanıyor…');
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
    showOverlay('Doğrudan bağlantı kurulamadı, alternatif yol hazırlanıyor…');
    try {
      const r = await fetch('/connect', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id }) });
      const j = await r.json().catch(() => ({}));
      if (!r.ok || !j.url) throw new Error(j.error || 'Bağlanılamadı.');
      openSocket(j.url, pw, name, 15); // yeni tünelin adresi birkaç saniye içinde erişilebilir olur
    } catch (e) {
      failed = true;
      showWebLogin(e.message || 'Bağlanılamadı.');
    }
    return;
  }

  transportKind = 'tunnel';
  let target = id;
  let retries = 0;
  if (!webMode && isHubId(id)) {
    showOverlay('Karşı cihaza ulaşılıyor…');
    try {
      const r = await fetch('/api/resolve', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id }),
      });
      if (!r.ok) throw new Error((await r.text()).trim() || 'Bağlanılamadı.');
      target = (await r.json()).url;
      retries = 15; // yeni tünelin DNS kaydının yayılması ~10-20 sn sürebilir
    } catch (e) {
      // Sunucuda yoksa ve tünel adresine benziyorsa (kelime-kelime-kelime) öyle dene.
      if (/^\d+$/.test(id) || !id.includes('-')) {
        failed = true;
        showOverlay(e.message || 'Bağlanılamadı.', true);
        return;
      }
    }
  }
  openSocket(target, pw, name, retries);
}

function openSocket(target, pw, name, retries) {
  showOverlay('Bağlanıyor…');
  const sock = new WebSocket(wsURL(target));
  sock.binaryType = 'arraybuffer';
  attach(sock, pw, name, retries > 0
    ? () => { showOverlay('Bağlantı hazırlanıyor…'); setTimeout(() => openSocket(target, pw, name, retries - 1), 1500); }
    : null);
}

// attach: WebSocket ya da DirectSocket'i oturuma bağlar (ikisi aynı arayüzü sunar).
function attach(sock, pw, name, onEarlyFail) {
  ws = sock;
  let opened = false;
  const start = async () => {
    opened = true;
    showOverlay('Kimlik doğrulanıyor…');
    h264Supported = await checkH264();
    $('codec').querySelector('option[value=h264]').disabled = !h264Supported;
    $('codec').nextElementSibling?._sync?.();
    sock.send(JSON.stringify({ t: 'auth', pw, name, h264: h264Supported, v: +$('quality').value, info: viewerInfo() }));
  };
  sock.onmessage = onMessage;
  sock.onclose = () => {
    if (ws !== sock) return;
    if (typeof call !== 'undefined' && call.state !== 'idle') { call.cleanup(); call.set('idle'); }
    connected = false;
    clearInputs(false);
    if (failed) return;
    if (!opened && onEarlyFail) { onEarlyFail(); return; }
    showOverlay(everConnected
      ? 'Bağlantı kapandı.'
      : 'Bağlanılamadı. ID doğru mu, karşı taraf çevrimiçi mi?', true);
  };
  if (sock.readyState === WebSocket.OPEN) start();
  else sock.onopen = start;
}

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
let secureOn = false;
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
    msgs.push('Yalnızca izliyorsun: karşı taraf fare ve klavye iznini kapattı.');
  }
  if (secureOn) {
    msgs.unshift('Karşı tarafta UAC onay ekranı ya da kilit ekranı açık. Windows bu ekranı korur: ' +
      'görüntü ve kontrol, ekran kapanınca geri gelir. Onayı karşı bilgisayarın başındaki kişi vermeli.');
  }
  for (const t of msgs) {
    const d = document.createElement('div');
    d.textContent = '⚠ ' + t;
    box.appendChild(d);
  }
  box.classList.toggle('hidden', !msgs.length);
}

function onMessage(ev) {
  if (typeof ev.data === 'string') {
    let m;
    try { m = JSON.parse(ev.data); } catch { return; }
    switch (m.t) {
      case 'wait':
        showOverlay('Bağlantı isteği gönderildi. Karşı tarafın kabul etmesi bekleniyor…');
        break;
      case 'init':
        // Boyut aynıysa tuvale dokunma: width/height atamak tuvali siler. Karşı taraf kodlayıcıyı
        // yeniden başlattığında (bit hızı değişimi, anahtar kare isteği) yeni kare gelene kadar
        // ekran kararmasın, son görüntü kalsın.
        if (canvas.width !== m.w) canvas.width = m.w;
        if (canvas.height !== m.h) canvas.height = m.h;
        connected = everConnected = true;
        applyFill();
        if (!soundOn || inCall) send({ t: 'snd', on: false });
        overlay.classList.add('hidden');
        canvas.focus();
        try {
          if (touchUI && !localStorage.getItem('touchTip')) {
            localStorage.setItem('touchTip', '1');
            toast('Basılı tut: sağ tık · İki kez dokun: çift tık · İki parmak: kaydır, yakınlaştır', 8000);
          }
        } catch {}
        break;
      case 'err':
        failed = true;
        if (webMode && !everConnected) showWebLogin(m.msg || 'Bağlanılamadı.');
        else showOverlay(m.msg || 'Hata', true);
        break;
      case 'rtc':
        call.handle(m.rtc);
        break;
      case 'perm':
        controlAllowed = !!m.control;
        $('permBadge').classList.toggle('hidden', !!m.control);
        renderWarnings();
        $('permBadge').title = 'Karşı taraf fare ve klavye iznini kapattı; ekranı yalnızca izleyebilirsin.';
        clipAllowed = !!m.clipboard;
        filesAllowed = m.files !== false;
        fileHello();
        setDrawAllowed(m.draw !== false); // eski sürümler alanı göndermez: serbest
        setGameAllowed(m.game !== false); // eski sürümler alanı göndermez: serbest
        break;
      case 'secure':
        secureOn = !!m.on;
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
          b.textContent = 'Karşı taraf kullanıyor · girişin bekletiliyor';
          b.className = 'badge';
          b.title = 'Karşı taraf fareyi/klavyeyi bıraktıktan 1 sn sonra kontrol sana döner.';
        } else if (m.mode === 'sim') {
          b.textContent = 'Aynı anda kullanım · hayalet imleç';
          b.className = 'badge sim';
          b.title = 'Karşı tarafın imleci oynamıyor; senin kendi (hayalet) imlecin var ve tıkladığın pencereye doğrudan komut gönderiliyor. ' +
            'Klasik uygulamalarda tıklama ve yazı çalışır; tarayıcılar, Electron uygulamaları, kısayollar ve sürükle-bırak çalışmaz.';
        } else {
          b.className = 'badge hidden';
        }
        break;
      }
      case 'warn':
        hostWarnings = m.msgs || [];
        renderWarnings();
        break;
      case 'clip':
        if (!webMode && $('clipSync').checked && typeof m.text === 'string') {
          lastClip = m.text;
          fetch('/api/clipboard', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ text: m.text }),
          }).catch(() => {});
        }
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
        toast('H.264 çözülemiyor, JPEG\'e geçiliyor');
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
    b.title = `${i + 1}. monitör · ${d.w}×${d.h}${d.primary ? ' · ana monitör' : ''}`;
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
    ? 'H.264' + (encoderName ? ' ' + encoderName.replace('h264_', '') : '') + (mode === 'rtp' ? ' (video kanalı)' : '')
    : 'JPEG';
  let host = '';
  if (hostStat) {
    host = `
Karşı taraf: ${hostStat.fps.toFixed(1)} kare/sn üretiyor, ekran yakalama ortalama ${hostStat.cap.toFixed(1)} ms, ` +
      `${hostStat.w}×${hostStat.h}, kare gecikmesi ${hostStat.rtt} ms, yolda en fazla ${hostStat.win} kare` +
      (hostStat.br ? `, hedef bit hızı ${(hostStat.br / 1e6).toFixed(1)} Mbps (bağlantıya göre ayarlanır).` : '.');
  }
  const mbps = (bytes * 8 / 1e6).toFixed(1);
  const via = transportKind === 'direct' ? 'Doğrudan' : transportKind === 'tunnel' ? 'Tünel' : '';
  $('vStat').textContent = `${via ? via + ' · ' : ''}${frames} fps · ${r} · ${mbps} Mbps`;
  // Oyun kolu açıkken üst çubuk gizli: sağ üstte küçük fps göstergesi.
  const pf = $('padFps');
  pf.textContent = `${frames} fps · ${r}`;
  pf.className = 'pad-fps ' + (frames >= 50 ? 'ok' : frames >= 30 ? 'mid' : 'low');
  $('vStat').title = (via === 'Doğrudan' ? 'Doğrudan bağlantı (WebRTC): görüntü iki bilgisayar arasında doğrudan akıyor.\n' : via === 'Tünel' ? 'Tünel üzerinden (Cloudflare): doğrudan bağlantı kurulamadı ya da desteklenmiyor.\n' : '') +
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
  e.preventDefault();
  if (!webMode && e.code === 'KeyV' && (e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey) {
    // Panoda kopyalanmış dosya varsa V gönderilmez: dosyalar karşıya gider ve orada yapıştırılır.
    // Yoksa V (panodaki metin önce eşitlenerek) normal gönderilir.
    if (e.repeat || vPending) return;
    const ctx = vPending = { up: false };
    pasteCheck().then((files) => {
      if (files) pasteFiles(files);
      else {
        send({ t: 'k', c: 'KeyV', d: true, ch: '' });
        if (ctx.up) send({ t: 'k', c: 'KeyV', d: false });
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
  if (!filesAllowed) { toast('Karşı taraf dosya almayı kapatmış.'); return null; }
  return files;
}
// Kopyalanmış dosyaları karşıya gönderir; hepsi gelince karşı bilgisayar onları kendi panosuna
// koyup Ctrl+V basar (uzaktaki kişinin baktığı klasöre ya da masaüstüne kopyalanır).
async function pasteFiles(files) {
  const group = 'p' + Date.now().toString(36);
  toast(files.length === 1 ? `Yapıştırılıyor: ${files[0].name}` : `${files.length} dosya yapıştırılıyor…`);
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
  setLbl($('fs'), on ? 'Tam ekrandan çık' : 'Tam ekran');
  if (!on && navigator.keyboard && navigator.keyboard.unlock) navigator.keyboard.unlock();
});

$('disc').onclick = () => {
  failed = true;
  if (ws) ws.close();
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
  setLbl(btn, state === 'calling' ? 'Aramayı iptal et'
    : state === 'connecting' || state === 'active' ? 'Görüşmeyi kapat'
    : 'Sesli görüşme');
  btn.classList.toggle('hidden', state === 'incoming');
  $('muteBtn').classList.toggle('hidden', state !== 'active');
  if (state !== 'active') setLbl($('muteBtn'), 'Sessize al');
  const bar = $('callBar');
  if (state === 'incoming') {
    $('callText').textContent = 'Karşı taraf sesli görüşme başlatmak istiyor.';
    $('callAccept').classList.remove('hidden');
    $('callReject').textContent = 'Reddet';
    bar.classList.remove('hidden');
  } else if (info && (state === 'error' || state === 'idle' || state === 'calling' || state === 'connecting')) {
    $('callText').textContent = info;
    $('callAccept').classList.add('hidden');
    $('callReject').textContent = state === 'calling' || state === 'connecting' ? 'İptal' : 'Tamam';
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
  setLbl($('muteBtn'), call.toggleMute() ? 'Sesi aç' : 'Sessize al');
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
const VIEW_VER = '1797104491';
let rxState = 'yok';
function viewerInfo() {
  const ua = navigator.userAgent;
  const os = /iPhone|iPad|iPod/.test(ua) ? 'iOS' : /Android/.test(ua) ? 'Android' : /Windows/.test(ua) ? 'Windows' : /Mac OS/.test(ua) ? 'macOS' : 'diğer';
  const br = /EdgA?\/(\d+)/.exec(ua) ? 'Edge ' + /EdgA?\/(\d+)/.exec(ua)[1]
    : /CriOS\/(\d+)/.exec(ua) ? 'Chrome(iOS) ' + /CriOS\/(\d+)/.exec(ua)[1]
      : /Chrome\/(\d+)/.exec(ua) ? 'Chrome ' + /Chrome\/(\d+)/.exec(ua)[1]
        : /Version\/([\d.]+).*Safari/.exec(ua) ? 'Safari ' + /Version\/([\d.]+)/.exec(ua)[1]
          : /Firefox\/(\d+)/.exec(ua) ? 'Firefox ' + /Firefox\/(\d+)/.exec(ua)[1] : 'bilinmiyor';
  const pwa = (navigator.standalone === true || window.matchMedia('(display-mode: standalone)').matches || window.matchMedia('(display-mode: fullscreen)').matches) ? ', ana ekran' : '';
  return `${VIEW_VER} · ${os} ${br}${pwa} · video alıcısı: ${rxState} · rVFC: ${rv.requestVideoFrameCallback ? 'var' : 'yok'}`;
}

function addVideoReceiver(pc) {
  try {
    rxState = 'açılıyor';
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
    rxState = 'açık';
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
  if (announce) toast(soundOn ? 'Bilgisayarın sesi açık' : 'Bilgisayarın sesi kapalı');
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

const touchUI = window.matchMedia('(pointer: coarse)').matches || 'ontouchstart' in window;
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

// ---- oyun kolu ----
// Ekran üstü kol (dokunmatik) ve tarayıcıya bağlı gerçek kol (Gamepad API) tek bir XInput
// durumunda birleşir ve "pad" mesajıyla gönderilir: yalnızca değişince (en çok ~120 Hz),
// ayrıca saniyede bir canlılık tekrarı. Karşı bilgisayarda sanal Xbox 360 kolu olarak görünür.
const XB = {
  up: 0x0001, down: 0x0002, left: 0x0004, right: 0x0008, start: 0x0010, back: 0x0020,
  l3: 0x0040, r3: 0x0080, lb: 0x0100, rb: 0x0200, guide: 0x0400,
  a: 0x1000, b: 0x2000, x: 0x4000, y: 0x8000,
};
const PAD_ZERO = { b: 0, lt: 0, rt: 0, lx: 0, ly: 0, rx: 0, ry: 0 };
const gp = {
  open: false,
  v: { ...PAD_ZERO },   // ekran üstü kol
  phys: null,           // gerçek kol (yoksa null)
  physKey: '',
  last: '', lastAt: 0, timer: 0, raf: 0, poll: 0, permWarn: 0,
  ptrs: new Map(),      // pointerId -> {el, c, stick?, knob?}
};

function padState() {
  const v = gp.v, p = gp.phys;
  if (!p) return v;
  const ax = (a, b) => (Math.abs(a) >= Math.abs(b) ? a : b);
  return {
    b: v.b | p.b, lt: Math.max(v.lt, p.lt), rt: Math.max(v.rt, p.rt),
    lx: ax(p.lx, v.lx), ly: ax(p.ly, v.ly), rx: ax(p.rx, v.rx), ry: ax(p.ry, v.ry),
  };
}
const padKey = (s) => [s.b, s.lt, s.rt, s.lx, s.ly, s.rx, s.ry].join(',');
const ZERO_KEY = padKey(PAD_ZERO);

function padFlush(force) {
  gp.timer = 0;
  if (!connected) return;
  const s = padState();
  const key = padKey(s);
  if (key === gp.last && !force) return;
  if (!controlAllowed) {
    if (key !== ZERO_KEY && Date.now() - gp.permWarn > 5000) {
      gp.permWarn = Date.now();
      toast('Karşı taraf fare/klavye iznini kapattı: oyun kolu kullanılamaz.');
    }
    return;
  }
  if (!gameAllowed) {
    // Karşı taraf zaten yok sayar; kolu kullanan neden çalışmadığını bilsin (bir kez).
    if (key !== ZERO_KEY && !gp.gameWarn) {
      gp.gameWarn = true;
      toast('Oyun kolu yalnızca karşı bilgisayarda oyun modu açıkken çalışır.');
    }
    return;
  }
  gp.last = key;
  gp.lastAt = performance.now();
  send({ t: 'pad', ...s });
}

// padChanged: değişiklik en çok 8 ms'de bir (~120 Hz) gönderilir; arada gelenler birleşir.
function padChanged() {
  if (gp.timer) return;
  const wait = Math.max(0, 8 - (performance.now() - gp.lastAt));
  if (wait === 0) padFlush(false);
  else gp.timer = setTimeout(() => padFlush(false), wait);
}

// Canlılık: karşı taraf 2,5 sn mesaj almazsa kolu sıfırlar (bağlantı takıldıysa tuş basılı kalmasın).
setInterval(() => {
  if ((gp.open || gp.phys) && connected && performance.now() - gp.lastAt >= 950) padFlush(true);
}, 250);

// padReset: her şeyi bırak (kol kapandı, sayfa gizlendi).
function padReset() {
  for (const el of $('gpad').querySelectorAll('.on')) el.classList.remove('on');
  for (const k of $('gpad').querySelectorAll('.gp-knob')) k.style.transform = '';
  gp.ptrs.clear();
  camStop();
  gp.v = { ...PAD_ZERO };
  if (gp.last && gp.last !== ZERO_KEY || padKey(padState()) !== ZERO_KEY) padFlush(true);
}

// ---- gerçek kol (Gamepad API, "standard" düzen) ----
// Düğme sırası: 0 A, 1 B, 2 X, 3 Y, 4 LB, 5 RB, 6 LT, 7 RT, 8 Back, 9 Start, 10 L3, 11 R3,
// 12-15 yön tuşları, 16 Guide. Eksenler: 0/1 sol çubuk, 2/3 sağ çubuk (aşağı pozitif).
const STD_BITS = [XB.a, XB.b, XB.x, XB.y, XB.lb, XB.rb, 0, 0, XB.back, XB.start, XB.l3, XB.r3, XB.up, XB.down, XB.left, XB.right, XB.guide];

function stickVal(x, y, dz) {
  // Yuvarlak ölü bölge: merkezdeki titreme gönderilmez, dışarısı 0..1'e yeniden ölçeklenir.
  const m = Math.hypot(x, y);
  if (m < dz) return [0, 0];
  const k = Math.min(1, (m - dz) / (1 - dz)) / m;
  return [Math.round(x * k * 32767), Math.round(-y * k * 32767)];
}

function connectedPads() {
  return navigator.getGamepads ? [...navigator.getGamepads()].filter((g) => g && g.connected) : [];
}

function readGamepads() {
  let s = null;
  for (const g of connectedPads()) {
    if (g.mapping !== 'standard') continue;
    s = s || { ...PAD_ZERO };
    g.buttons.forEach((btn, i) => { if (btn.pressed && STD_BITS[i]) s.b |= STD_BITS[i]; });
    const trig = (i) => (g.buttons[i] ? Math.round(Math.max(g.buttons[i].value, g.buttons[i].pressed ? 1 : 0) * 255) : 0);
    s.lt = Math.max(s.lt, trig(6));
    s.rt = Math.max(s.rt, trig(7));
    const [lx, ly] = stickVal(g.axes[0] || 0, g.axes[1] || 0, 0.08);
    const [rx, ry] = stickVal(g.axes[2] || 0, g.axes[3] || 0, 0.08);
    if (Math.abs(lx) > Math.abs(s.lx)) s.lx = lx;
    if (Math.abs(ly) > Math.abs(s.ly)) s.ly = ly;
    if (Math.abs(rx) > Math.abs(s.rx)) s.rx = rx;
    if (Math.abs(ry) > Math.abs(s.ry)) s.ry = ry;
  }
  return s;
}

// Kol hem her çizimde hem arada 4 ms'de bir okunur: yalnızca çizimde okumak (60 Hz ekranda)
// her girdiye 17 ms'ye kadar gecikme ekliyordu.
const PAD_POLL = 4;
// Ölçüm: kol tarayıcıya ne sıklıkta yeni durum bildiriyor (Bluetooth), ne kadar geç okunuyor.
const pst = { ts: 0, n: 0, gap: 0, late: 0, t0: 0 };
function padStat(now) {
  const ts = Math.max(0, ...connectedPads().map((g) => g.timestamp || 0));
  if (!ts || ts === pst.ts) return;
  const gap = ts - pst.ts;
  pst.ts = ts;
  if (gap > 500) { pst.n = pst.gap = pst.late = 0; pst.t0 = now; return; } // kol bırakılmıştı: yeniden başla
  pst.n++;
  pst.gap = Math.max(pst.gap, gap);
  pst.late += Math.max(0, now - ts);
  if (now - pst.t0 < 5000) return;
  if (connected) send({ t: 'padinfo', x: Math.round(pst.n * 1000 / (now - pst.t0)), y: Math.round(pst.gap), v: Math.round(pst.late / pst.n) });
  pst.n = pst.gap = pst.late = 0;
  pst.t0 = now;
}

function padPoll() {
  clearTimeout(gp.poll);
  cancelAnimationFrame(gp.raf);
  gp.raf = gp.poll = 0;
  if (document.hidden) return;
  const s = readGamepads();
  if (s) padStat(performance.now());
  const key = s ? padKey(s) : '';
  if (key !== gp.physKey) {
    gp.physKey = key;
    gp.phys = s;
    padChanged();
    if (s && key !== ZERO_KEY && gp.open) setPadPhys(true);
  }
  if (!s) setPadPhys(false);
  if (connectedPads().length) schedulePad();
}

// Gerçek kol kullanılınca ekran üstü kol gizlenir (yalnızca üstteki küçük düğmeler kalır,
// dokunuşlar ekrana gider); gerçek kol çıkınca geri gelir. Takılı olması yetmez, girdi
// beklenir: bazı telefonlar kol olmayan aygıtları da kol diye bildirir.
function setPadPhys(on) {
  if (on === document.body.classList.contains('pad-phys')) return;
  document.body.classList.toggle('pad-phys', on);
  if (on) padReset(); // ekranda basılı kalan düğme olmasın
  else if (gp.open) toast('Oyun kolu ayrıldı: ekrandaki kol geri geldi.');
}
function schedulePad() {
  gp.raf = requestAnimationFrame(padPoll);
  gp.poll = setTimeout(padPoll, PAD_POLL);
}
function startPadPoll() { if (!gp.raf && !document.hidden) schedulePad(); }

window.addEventListener('gamepadconnected', (e) => {
  const name = (e.gamepad.id || 'Oyun kolu').replace(/\s*\(.*$/, '').slice(0, 40);
  toast(e.gamepad.mapping === 'standard'
    ? `Oyun kolu algılandı: ${name}`
    : `Oyun kolu algılandı (${name}) ama düğme düzeni tanınmadı; Xbox ya da PlayStation kolu dene.`);
  startPadPoll();
});
window.addEventListener('gamepaddisconnected', () => startPadPoll());
document.addEventListener('visibilitychange', () => {
  if (document.hidden) {
    // Sayfa arka plana geçti: karşı tarafta tuş basılı kalmasın.
    gp.phys = null;
    gp.physKey = '';
    padReset();
  } else startPadPoll();
});
startPadPoll(); // sayfa yenilendiyse kol zaten bağlı olabilir

// ---- ekran üstü kol ----
// Konumlar "u" biriminde (yatay telefonda ekran yüksekliğinin %1'i); y alttan ölçülür, x
// kendi kenarından (c: ortadan). Düzen: üst köşelerde tetik/omuz, solda yön tuşları ve altında
// sol çubuk, sağda ABXY ve altında sağ çubuk, en alt köşelerde L3/R3, üst ortada Back/kol/Start.
const PAD_LAYOUT = [
  { k: 'lt', side: 'l', x: 14, y: 86, s: 12, t: 'LT', trig: 'lt' },
  { k: 'lb', side: 'l', x: 29, y: 86, s: 12, t: 'LB', bit: XB.lb },
  { k: 'rb', side: 'r', x: 29, y: 86, s: 12, t: 'RB', bit: XB.rb },
  { k: 'rt', side: 'r', x: 14, y: 86, s: 12, t: 'RT', trig: 'rt' },
  { k: 'up', side: 'l', x: 20, y: 70, s: 11, t: '▲', bit: XB.up },
  { k: 'down', side: 'l', x: 20, y: 46, s: 11, t: '▼', bit: XB.down },
  { k: 'left', side: 'l', x: 8, y: 58, s: 11, t: '◀', bit: XB.left },
  { k: 'right', side: 'l', x: 32, y: 58, s: 11, t: '▶', bit: XB.right },
  { k: 'y', side: 'r', x: 20, y: 70, s: 12, t: 'Y', bit: XB.y },
  { k: 'a', side: 'r', x: 20, y: 46, s: 12, t: 'A', bit: XB.a },
  { k: 'x', side: 'r', x: 32, y: 58, s: 12, t: 'X', bit: XB.x },
  { k: 'b', side: 'r', x: 8, y: 58, s: 12, t: 'B', bit: XB.b },
  { k: 'ls', side: 'l', x: 31, y: 21, s: 30, stick: 'l' },
  { k: 'rs', side: 'r', x: 31, y: 21, s: 30, stick: 'r' },
  { k: 'l3', side: 'l', x: 7, y: 8, s: 10, t: 'L3', bit: XB.l3 },
  { k: 'r3', side: 'r', x: 7, y: 8, s: 10, t: 'R3', bit: XB.r3 },
  { k: 'fill', side: 'c', x: -28, y: 91, s: 9, fill: true, title: 'Ekran oranı (siyah boşluklar)' },
  { k: 'back', side: 'c', x: -14, y: 91, s: 9, t: '◀', bit: XB.back, title: 'Back' },
  { k: 'hide', side: 'c', x: 0, y: 91, s: 9, hide: true, title: 'Kolu gizle' },
  { k: 'start', side: 'c', x: 14, y: 91, s: 9, t: '▶', bit: XB.start, title: 'Start' },
  { k: 'snd', side: 'c', x: 28, y: 91, s: 9, snd: true, title: 'Bilgisayarın sesi (aç/kapat)' },
  { k: 'menu', side: 'c', x: 42, y: 91, s: 9, menu: true, title: 'Menü ve ayarlar' },
];

function buildPad() {
  const root = $('gpad');
  const u = (n) => `calc(var(--u) * ${n})`;
  for (const c of PAD_LAYOUT) {
    const el = document.createElement('div');
    el.className = 'gp-ctl ' + (c.stick ? 'gp-stick' : 'gp-btn') + ' gp-' + c.k;
    el.style.width = el.style.height = u(c.s);
    el.style.bottom = `calc(${u(c.y - c.s / 2)} + env(safe-area-inset-bottom))`;
    if (c.side === 'l') el.style.left = `calc(${u(c.x - c.s / 2)} + env(safe-area-inset-left))`;
    else if (c.side === 'r') el.style.right = `calc(${u(c.x - c.s / 2)} + env(safe-area-inset-right))`;
    else el.style.left = `calc(50% + ${u(c.x - c.s / 2)})`;
    if (c.title) el.title = c.title;
    if (c.stick) {
      const knob = document.createElement('div');
      knob.className = 'gp-knob';
      el.appendChild(knob);
    } else if (c.hide) {
      el.innerHTML = $('padBtn').querySelector('svg').outerHTML;
    } else if (c.fill) {
      el.innerHTML = $('icFill').innerHTML;
    } else if (c.snd) {
      el.innerHTML = $('icSnd').innerHTML;
    } else if (c.menu) {
      el.innerHTML = $('menuBtn2').querySelector('svg').outerHTML;
    } else {
      el.textContent = c.t;
    }
    el.dataset.k = c.k;
    root.appendChild(el);
  }
}
buildPad();
const padCtl = Object.fromEntries(PAD_LAYOUT.map((c) => [c.k, c]));

function stickMove(ptr, e) {
  const r = ptr.el.getBoundingClientRect();
  const rad = r.width / 2;
  let dx = (e.clientX - (r.left + rad)) / rad, dy = (e.clientY - (r.top + rad)) / rad;
  const m = Math.hypot(dx, dy);
  if (m > 1) { dx /= m; dy /= m; } // yuvarlak sınır
  ptr.knob.style.transform = `translate(${dx * rad * 0.62}px, ${dy * rad * 0.62}px)`;
  const [x, y] = stickVal(dx, dy, 0.1);
  if (ptr.stick === 'l') { gp.v.lx = x; gp.v.ly = y; } else { gp.v.rx = x; gp.v.ry = y; }
  padChanged();
}

// ---- sağ çubuk yerine parmakla kaydırma ----
// Ekranın sağ yarısında (düğmelerin dışında) kaydırılan parmak kamerayı döndürür. İki kip:
// "mouse": kaydırma göreli fare hareketi olarak gider (PC oyunlarında fareyle bakma).
// "swipe": parmağın HIZI çubuğun itilme miktarına çevrilir (fareyi çubuğa çeviren araçların
//   yöntemi): parmak durunca kamera durur. Çubuk sona dayanırsa (oyunun dönüş hızı sınırı)
//   yetişmeyen kısım biriktirilir ve kısa bir süre daha döndürülür.
// Hassasiyet 1-100 üsteldir: 50 = 3 kat, her 17 adımda iki katına çıkar (1'de ≈0,4, 100'de 24).
let rsMode = 'stick', rsSens = 50;
try {
  const m = localStorage.getItem('rs');
  rsMode = m === 'swipe' || m === 'mouse' ? m : 'stick';
  const v = +localStorage.getItem('rsSens3');
  if (v >= 1 && v <= 100) rsSens = v;
} catch {}
const rsGain = () => 3 * Math.pow(8, (rsSens - 50) / 50);
const RS_DEAD = 0.26; // oyunlar çubuğun küçük sapmalarını yok sayar (≈%25): hep bu eşiğin üstünden başlar
const swiping = () => rsMode === 'swipe' || rsMode === 'mouse';
function applyRsMode() {
  document.body.classList.toggle('rs-swipe', swiping());
  $('rsMode').value = rsMode;
  $('rsSens').value = String(rsSens);
  $('rsSensVal').textContent = rsSens;
  $('rsSensRow').classList.toggle('hidden', !swiping());
}
$('rsMode').onchange = (e) => {
  rsMode = e.target.value;
  try { localStorage.setItem('rs', rsMode); } catch {}
  camStop();
  padChanged();
  applyRsMode();
};
$('rsSens').oninput = (e) => {
  rsSens = +e.target.value || 50;
  $('rsSensVal').textContent = rsSens;
  try { localStorage.setItem('rsSens3', rsSens); } catch {}
};

// Fare kipinde birikmiş hareket (kesirler korunur), en çok ~120 Hz gönderilir.
const mrAcc = { x: 0, y: 0, timer: 0 };
function mrFlush() {
  mrAcc.timer = 0;
  const dx = Math.trunc(mrAcc.x), dy = Math.trunc(mrAcc.y);
  if (!dx && !dy) return;
  mrAcc.x -= dx; mrAcc.y -= dy;
  if (connected && controlAllowed) send({ t: 'mr', dx, dy });
}
applyRsMode();

// Çubuk kipi: cam.x/y = henüz döndürülmemiş kaydırma (çubuk tam itiliyken ms). Kaydırma ekler,
// her adımda dönen kadarı düşülür; miktar CAM_TAU'nun altındaysa çubuk o oranda itilir (parmak hızı).
const CAM_TAU = 30;     // yumuşatma (ms): dokunma olayları arasında çubuk titremesin
const CAM_MOVE = 120;   // parmak hareket ederken en çok bu kadar geriden gelir
const CAM_FLICK = 200;  // fırlatıp bırakınca en çok bu kadar daha döner
const CAM_STILL = 40;   // parmak bu kadar süredir kıpırdamıyorsa duruyor sayılır: birikim atılır
const cam = { x: 0, y: 0, at: 0, timer: 0 };
function camStop() {
  clearInterval(cam.timer);
  cam.x = cam.y = cam.timer = 0;
  gp.v.rx = gp.v.ry = 0;
}
function camLimit(max) {
  const d = Math.hypot(cam.x, cam.y);
  if (d > max) { cam.x *= max / d; cam.y *= max / d; }
}
function camStep() {
  const now = performance.now(), dt = Math.min(50, now - cam.at);
  cam.at = now;
  const finger = [...gp.ptrs.values()].find((p) => p.swipe);
  camLimit(!finger ? CAM_FLICK : now - finger.at > CAM_STILL ? CAM_TAU : CAM_MOVE);
  const d = Math.hypot(cam.x, cam.y);
  const use = d * (1 - Math.exp(-dt / CAM_TAU)), m = Math.min(1, d / CAM_TAU);
  if (m < 0.02) {
    // Parmak hâlâ ekrandaysa küçük birikim silinmez: çok yavaş kaydırma da toplanıp sayılır.
    const { x, y } = cam;
    camStop();
    if (finger) { cam.x = x; cam.y = y; }
    padChanged();
    return;
  }
  const ux = cam.x / d, uy = cam.y / d, out = (RS_DEAD + (1 - RS_DEAD) * m) * 32767;
  const left = Math.max(0, d - Math.min(dt, use));
  cam.x = ux * left;
  cam.y = uy * left;
  gp.v.rx = Math.round(ux * out);
  gp.v.ry = Math.round(-uy * out);
  padChanged();
}

function swipeMove(ptr, e) {
  const dx = e.clientX - ptr.x, dy = e.clientY - ptr.y, g = rsGain();
  ptr.x = e.clientX; ptr.y = e.clientY;
  if (rsMode === 'mouse') {
    // Parmak hareketi birebir fare hareketi. Ekran yoğunluğuna bağlı değil: her telefonda aynı his.
    mrAcc.x += dx * 4.5 * g;
    mrAcc.y += dy * 4.5 * g;
    if (!mrAcc.timer) mrAcc.timer = setTimeout(mrFlush, 8);
    return;
  }
  ptr.at = performance.now();
  // Ters yöne çekilince eski yönde birikeni bitirmesi beklenmez (1 px'lik titreme sayılmaz).
  const len = Math.hypot(dx, dy), back = len ? (cam.x * dx + cam.y * dy) / len : 0;
  if (back < 0 && len >= 1.5) { cam.x -= back * dx / len; cam.y -= back * dy / len; }
  cam.x += dx * g / 2.4;
  cam.y += dy * g / 2.4;
  if (!cam.timer) {
    cam.at = performance.now();
    cam.timer = setInterval(camStep, 10);
  }
}

function padDown(e) {
  e.preventDefault();
  e.stopPropagation();
  const el = e.target.closest('.gp-ctl');
  if (!el) {
    // Kolun boş yerine dokunuş alttaki ekrana gitmez; parmakla kaydırma açıksa sağ yarıda kamera.
    if (swiping() && e.clientX > window.innerWidth / 2 && ![...gp.ptrs.values()].some((p) => p.swipe)) {
      try { gpadEl.setPointerCapture(e.pointerId); } catch {}
      // Yeni dokunuş, önceki kaydırmadan kalan dönüşü durdurur (parmağı koyunca kamera sabit).
      // Önce sıfırla, sonra gönder: tersi, çubuğun son itili hâlini gönderip orada bırakırdı.
      camStop();
      padChanged();
      gp.ptrs.set(e.pointerId, { swipe: true, x: e.clientX, y: e.clientY, at: performance.now() });
    }
    return;
  }
  const c = padCtl[el.dataset.k];
  if (c.hide) { setPad(false); return; }
  if (c.fill) { cycleFill(); return; }
  if (c.snd) { setSound(!soundOn, true); return; }
  if (c.menu) { setMenu(true); return; } // kol açık kalır; menü üstünde açılır
  try { el.setPointerCapture(e.pointerId); } catch {}
  el.classList.add('on');
  if (c.stick) {
    const ptr = { el, c, stick: c.stick, knob: el.firstChild };
    gp.ptrs.set(e.pointerId, ptr);
    stickMove(ptr, e);
    return;
  }
  gp.ptrs.set(e.pointerId, { el, c });
  if (c.trig) gp.v[c.trig] = 255;
  else gp.v.b |= c.bit;
  if (navigator.vibrate) navigator.vibrate(8);
  padChanged();
}

function padMove(e) {
  const ptr = gp.ptrs.get(e.pointerId);
  if (!ptr) return;
  e.preventDefault();
  if (ptr.swipe) {
    const list = e.getCoalescedEvents ? e.getCoalescedEvents() : [];
    swipeMove(ptr, list.length ? list[list.length - 1] : e);
  } else if (ptr.stick) stickMove(ptr, e);
}

function padUp(e) {
  const ptr = gp.ptrs.get(e.pointerId);
  if (!ptr) return;
  e.preventDefault();
  gp.ptrs.delete(e.pointerId);
  if (ptr.swipe) return; // kalan dönüş camStep'te tamamlanır
  const { el, c } = ptr;
  // Aynı düğmeye başka bir parmak hâlâ basıyorsa bırakma.
  if ([...gp.ptrs.values()].some((p) => p.el === el)) return;
  el.classList.remove('on');
  if (c.stick) {
    ptr.knob.style.transform = ''; // merkeze dön
    if (c.stick === 'l') { gp.v.lx = 0; gp.v.ly = 0; } else { gp.v.rx = 0; gp.v.ry = 0; }
  } else if (c.trig) gp.v[c.trig] = 0;
  else gp.v.b &= ~c.bit;
  padChanged();
}

const gpadEl = $('gpad');
gpadEl.addEventListener('pointerdown', padDown, { passive: false });
gpadEl.addEventListener('pointermove', padMove, { passive: false });
gpadEl.addEventListener('pointerup', padUp, { passive: false });
gpadEl.addEventListener('pointercancel', padUp, { passive: false });
gpadEl.addEventListener('contextmenu', (e) => e.preventDefault());

function setPad(open) {
  gp.open = open;
  document.body.classList.remove('pad-phys'); // elle açılınca ekran kolu görünür, gerçek kol kullanılınca gizlenir
  gpadEl.classList.toggle('hidden', !open);
  document.body.classList.toggle('pad-open', open);
  $('padBtn').classList.toggle('on', open);
  if (open) {
    if (document.activeElement === kb) kb.blur();
    if (zoom.s !== 1) { zoom.s = 1; applyZoom(); }
    if (window.matchMedia('(orientation: portrait)').matches) {
      toast('Telefonu yatay çevirirsen kol daha rahat kullanılır.');
    }
  } else padReset();
}
$('padBtn').onclick = () => setPad(!gp.open);

// Oyun kolu yalnızca karşı bilgisayarda oyun modu açıkken: kapanınca kol kapanır, düğmesi gizlenir.
let gameAllowed = true;
function setGameAllowed(on) {
  if (on === gameAllowed) return;
  gameAllowed = on;
  gp.gameWarn = false;
  gp.last = ''; // karşı taraf kolu sıfırladı: açılınca durum yeniden gönderilsin
  document.body.classList.toggle('no-game', !on);
  if (!on && gp.open) {
    setPad(false);
    toast('Karşı taraf oyun modunu kapattı: oyun kolu kullanılamaz.');
  }
}

// Karşı taraftan: sanal kol takıldı / takılamadı (ör. ViGEmBus kurulu değil).
function onPadStat(m) {
  if (m.ok) {
    padWarn = '';
    toast('Oyun kolu bağlandı: karşı bilgisayarda Xbox 360 kolu olarak görünüyor.');
  } else {
    padWarn = m.msg || 'Oyun kolu bağlanamadı.';
    toast(padWarn);
  }
  renderWarnings();
}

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
const FILL_NAMES = { fit: 'Sığdır', cover: 'Doldur (kenarı kırp)', stretch: 'Uzat' };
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
  if (announce) toast('Ekran oranı: ' + FILL_NAMES[mode]);
}
function cycleFill() { setFill({ fit: 'cover', cover: 'stretch', stretch: 'fit' }[fillMode], true); }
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
  window.matchMedia('(display-mode: standalone)').matches || window.matchMedia('(display-mode: fullscreen)').matches;
let installEvt = null;
window.addEventListener('beforeinstallprompt', (e) => {
  e.preventDefault();
  installEvt = e;
  $('installBtn').classList.remove('hidden');
});
window.addEventListener('appinstalled', () => { installEvt = null; $('installBtn').classList.add('hidden'); });
if (webMode && isIOS && !standalone) $('installBtn').classList.remove('hidden');
function iosInstallHint() {
  toast('Tam ekran için: Safari\'de Paylaş düğmesi (kare ve yukarı ok) → "Ana Ekrana Ekle". ' +
    'Ana ekrandaki Meetdesk simgesinden açınca tarayıcı çubukları olmadan tam ekran açılır.', 9000);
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
  b.textContent = `${list.length} kişi`;
  b.title = 'Bu bilgisayara bağlı olanlar:\n' + list.map((p) => (p.id === me ? p.name + ' (sen)' : p.name)).join('\n');
}

// ---- ekrana çizim ----
// Çizgiler görüntüye gömülmez: her izleyici kendi ekranında çizer, karşı bilgisayar da kendi
// ekranında saydam bir katmanda gösterir. Koordinatlar izlenen monitöre göre 0..10000.

const ink = $('ink');
const ictx = ink.getContext('2d');
const strokes = new Map(); // id -> {tool, col, wd, d, p: [x,y,...], e, t (bitiş), n (çizen)}
let inkDisp = 0;
let inkDirty = true;
let drawMode = false;
let inkTool = 'pen';
let inkCol = '#ff453a';
let myK = 0;
let drawing = null; // {id, k, pending: []}
const LASER_LIFE = 1500;
const PEN_WIDTH = 4, LASER_WIDTH = 6;

function setDrawMode(on) {
  drawMode = on;
  document.body.classList.toggle('drawing', on);
  $('inkBar').classList.toggle('hidden', !on);
  $('drawBtn').classList.toggle('on', on);
  setLbl($('drawBtn'), on ? 'Çizimi bitir' : 'Çiz');
  if (on) {
    $('inkBar').style.setProperty('--vbar-h', $('bar').getBoundingClientRect().bottom + 'px');
    if (typeof setMenu === 'function') setMenu(false);
  } else {
    endStroke();
    canvas.focus();
  }
}
// Çizim ve işaret etme karşı tarafın iznine bağlı (varsayılan kapalı). İzin yoksa düğme
// izin ister; karşı taraf onaylayınca çizim kendiliğinden açılır.
let drawAllowed = true;
let drawAskedAt = 0;
function setDrawAllowed(on) {
  const was = drawAllowed;
  drawAllowed = on;
  $('drawBtn').classList.toggle('locked', !on);
  $('drawBtn').title = on ? 'Çiz ve işaret et: bağlı herkes ve karşı taraf görür' : 'Çizim için karşı tarafın izni gerekiyor: tıklayınca izin istenir';
  if (!on && drawMode) setDrawMode(false);
  if (on && !was && drawAskedAt) {
    drawAskedAt = 0;
    toast('Çizim izni verildi');
    if (connected && !drawMode) setDrawMode(true);
  }
}
$('drawBtn').onclick = (e) => {
  e.currentTarget.blur();
  if (!drawAllowed && !drawMode) {
    if (!connected) return;
    if (Date.now() - drawAskedAt < 10000) { toast('İzin bekleniyor…'); return; }
    drawAskedAt = Date.now();
    send({ t: 'askdraw' });
    toast('Çizim izni istendi. Karşı taraf onaylayınca çizebilirsin.');
    return;
  }
  if (connected || drawMode) setDrawMode(!drawMode);
};
$('inkDone').onclick = () => setDrawMode(false);
for (const b of document.querySelectorAll('#inkBar [data-tool]')) {
  b.onclick = () => {
    inkTool = b.dataset.tool;
    for (const x of document.querySelectorAll('#inkBar [data-tool]')) x.classList.toggle('on', x === b);
  };
}
for (const b of document.querySelectorAll('#inkBar [data-col]')) {
  b.onclick = () => {
    inkCol = b.dataset.col;
    for (const x of document.querySelectorAll('#inkBar [data-col]')) x.classList.toggle('on', x === b);
  };
}
function myID(k) { return (mySid == null ? 'me' : mySid) + ':' + k; }
function inkUndo() {
  // Yerelde de hemen sil; karşı taraf herkese "dru" gönderir.
  let last = null;
  for (const [id, st] of strokes) if (st.mine && st.tool === 'pen') last = id;
  if (last) { strokes.delete(last); inkDirty = true; }
  send({ t: 'dru' });
}
$('inkUndo').onclick = inkUndo;
$('inkWipe').onclick = () => { strokes.clear(); inkDirty = true; send({ t: 'drc' }); };

function inkMessage(m) {
  if (m.t === 'drc') { strokes.clear(); inkDirty = true; return; }
  if (m.t === 'dru') { strokes.delete(m.id); inkDirty = true; return; }
  if (typeof m.id !== 'string' || !Array.isArray(m.p)) return;
  let st = strokes.get(m.id);
  if (!st) {
    st = { tool: m.tool, col: m.col, wd: m.wd || PEN_WIDTH, d: m.d | 0, p: [], e: false, t: 0, n: m.n || '' };
    strokes.set(m.id, st);
  }
  for (const v of m.p) st.p.push(v);
  st.u = performance.now();
  if (m.e) { st.e = true; st.t = st.u; }
  inkDirty = true;
}

function normPoint(e) {
  const r = canvas.getBoundingClientRect();
  return [
    Math.round(Math.max(0, Math.min(1, (e.clientX - r.left) / r.width)) * 10000),
    Math.round(Math.max(0, Math.min(1, (e.clientY - r.top) / r.height)) * 10000),
  ];
}

function flushStroke(end) {
  if (!drawing) return;
  if (!drawing.pending.length && !end) return;
  // Mesaj başına en çok 500 nokta (1000 sayı)
  while (drawing.pending.length > 1000) {
    send({ t: 'dr', k: drawing.k, tool: drawing.tool, col: drawing.col, wd: drawing.wd, p: drawing.pending.splice(0, 1000), e: false });
  }
  send({ t: 'dr', k: drawing.k, tool: drawing.tool, col: drawing.col, wd: drawing.wd, p: drawing.pending.splice(0), e: !!end });
}
setInterval(() => flushStroke(false), 40);

function endStroke() {
  if (!drawing) return;
  flushStroke(true);
  const st = strokes.get(drawing.id);
  if (st) { st.e = true; st.t = performance.now(); }
  drawing = null;
  inkDirty = true;
}

ink.addEventListener('pointerdown', (e) => {
  if (!drawMode || !connected) return;
  if (e.pointerType === 'mouse' && e.button !== 0) return;
  if (drawing) return; // ikinci parmak: yok say
  e.preventDefault();
  if (inkTool === 'ping') {
    const [x, y] = normPoint(e);
    send({ t: 'pt', x, y });
    addPing(x, y, inkDisp, myColor(), '');
    return;
  }
  ink.setPointerCapture(e.pointerId);
  myK++;
  const wd = inkTool === 'laser' ? LASER_WIDTH : PEN_WIDTH;
  drawing = { id: myID(myK), k: myK, pid: e.pointerId, tool: inkTool, col: inkCol, wd, pending: [] };
  strokes.set(drawing.id, { tool: inkTool, col: inkCol, wd, d: inkDisp, p: [], e: false, t: 0, mine: true });
  addPoints(e);
});
ink.addEventListener('pointermove', (e) => {
  if (!drawing || e.pointerId !== drawing.pid) return;
  e.preventDefault();
  addPoints(e);
});
function addPoints(e) {
  const st = strokes.get(drawing.id);
  const list = e.getCoalescedEvents ? e.getCoalescedEvents() : [];
  for (const ev of list.length ? list : [e]) {
    const [x, y] = normPoint(ev);
    const n = st.p.length;
    if (n >= 2 && Math.abs(st.p[n - 2] - x) + Math.abs(st.p[n - 1] - y) < 4) continue;
    st.p.push(x, y);
    drawing.pending.push(x, y);
  }
  inkDirty = true;
}
const stopDraw = (e) => { if (drawing && e.pointerId === drawing.pid) endStroke(); };
ink.addEventListener('pointerup', stopDraw);
ink.addEventListener('pointercancel', stopDraw);
ink.addEventListener('contextmenu', (e) => e.preventDefault());

// Katmanı görüntünün tam üstüne yerleştir ve gerekiyorsa yeniden çiz.
let inkRect = '';
function inkFrame(now) {
  requestAnimationFrame(inkFrame);
  const r = canvas.getBoundingClientRect();
  const sr = $('stage').getBoundingClientRect();
  const dpr = window.devicePixelRatio || 1;
  const key = [r.left, r.top, r.width, r.height, sr.left, sr.top, sr.right, sr.bottom, dpr].map(Math.round).join(',');
  if (key !== inkRect) {
    inkRect = key;
    Object.assign(ink.style, { left: r.left + 'px', top: r.top + 'px', width: r.width + 'px', height: r.height + 'px' });
    Object.assign(rv.style, { left: r.left + 'px', top: r.top + 'px', width: r.width + 'px', height: r.height + 'px' });
    // Görüntünün sahne dışında kalan kısmına (kaydırma / yakınlaştırma) çizilmesin.
    const cl = Math.max(0, sr.left - r.left), ct = Math.max(0, sr.top - r.top);
    const cr = Math.max(0, r.right - sr.right), cb = Math.max(0, r.bottom - sr.bottom);
    ink.style.clipPath = `inset(${ct}px ${cr}px ${cb}px ${cl}px)`;
    rv.style.clipPath = ink.style.clipPath;
    ink.width = Math.max(1, Math.round(r.width * dpr));
    ink.height = Math.max(1, Math.round(r.height * dpr));
    inkDirty = true;
  }
  let fading = false;
  for (const [id, st] of strokes) {
    if (st.tool !== 'laser') continue;
    // Bitmiş lazer söner; bağlantısı kopan kişinin yarım kalan lazeri 5 sn sonra silinir.
    if ((st.e && now - st.t > LASER_LIFE) || (!st.e && !st.mine && now - (st.u || 0) > 5000)) { strokes.delete(id); inkDirty = true; } else fading = true;
  }
  pings = pings.filter((p) => now - p.t0 < PING_LIFE);
  if (pings.length) fading = true;
  if (!inkDirty && !fading) return;
  inkDirty = false;
  drawInk(now);
  drawPings(now);
}
requestAnimationFrame(inkFrame);

function drawInk(now) {
  const W = ink.width, H = ink.height;
  ictx.clearRect(0, 0, W, H);
  if (!connected) return;
  const scale = W / 1600; // kalınlık: 1600 px genişliğe göre
  ictx.lineCap = 'round';
  ictx.lineJoin = 'round';
  for (const st of strokes.values()) {
    if (st.d !== inkDisp || !st.p.length) continue;
    const lw = Math.max(2 * (window.devicePixelRatio || 1), st.wd * scale);
    ictx.save();
    if (st.tool === 'laser') {
      const a = st.e ? Math.max(0, 1 - (now - st.t) / LASER_LIFE) : 1;
      ictx.globalAlpha = a;
      ictx.shadowColor = st.col;
      ictx.shadowBlur = 12 * (window.devicePixelRatio || 1);
    }
    ictx.strokeStyle = st.col;
    ictx.fillStyle = st.col;
    ictx.lineWidth = lw;
    const X = (v) => v / 10000 * W, Y = (v) => v / 10000 * H;
    if (st.p.length === 2) {
      ictx.beginPath();
      ictx.arc(X(st.p[0]), Y(st.p[1]), lw / 2, 0, Math.PI * 2);
      ictx.fill();
    } else {
      ictx.beginPath();
      ictx.moveTo(X(st.p[0]), Y(st.p[1]));
      for (let i = 2; i < st.p.length; i += 2) ictx.lineTo(X(st.p[i]), Y(st.p[i + 1]));
      ictx.stroke();
    }
    // Çizen kişinin adı (başkasının çizgisi sürerken)
    if (!st.mine && !st.e && st.n) {
      const n = st.p.length;
      ictx.globalAlpha = 1;
      ictx.shadowBlur = 0;
      const fs = 12 * (window.devicePixelRatio || 1);
      ictx.font = `600 ${fs}px system-ui, sans-serif`;
      const tw = ictx.measureText(st.n).width;
      const x = X(st.p[n - 2]) + 10, y = Y(st.p[n - 1]) + 10;
      ictx.fillStyle = st.col;
      ictx.fillRect(x, y, tw + fs, fs * 1.6);
      ictx.fillStyle = st.col === '#ffffff' || st.col === '#ffd60a' ? '#000' : '#fff';
      ictx.fillText(st.n, x + fs / 2, y + fs * 1.15);
    }
    ictx.restore();
  }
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
  $('sideCount').textContent = list.length > 1 ? `· ${list.length} kişi` : '';
  const ul = $('vPeople');
  ul.innerHTML = '';
  // Karşı bilgisayarın başındaki kişi (sohbet ve sesli görüşmede o da var)
  const hostRow = [{ id: 0, name: 'Bilgisayarın başındaki kişi', color: '#f5f5f7', host: true }];
  for (const p of hostRow.concat(list)) {
    const li = document.createElement('li');
    li.dataset.id = p.id;
    const av = document.createElement('span');
    av.className = 'avatar sm';
    av.style.setProperty('--c', p.color || '#777b84');
    av.textContent = p.host ? '' : (p.name || '?').trim().split(/\s+/).map((w) => w[0]).slice(0, 2).join('').toUpperCase();
    if (p.host) av.classList.add('host');
    if (speakingIds.has(p.id)) av.classList.add('speaking');
    const nm = document.createElement('span');
    nm.className = 'vp-name';
    nm.textContent = p.name + (p.id === me ? ' (sen)' : '');
    const st = document.createElement('span');
    st.className = 'vp-meta';
    st.textContent = p.host ? 'ev sahibi' : p.control ? 'kontrol' : 'izliyor';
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
let colorPicked = false;
for (const b of document.querySelectorAll('#inkBar [data-col]')) b.addEventListener('click', () => { colorPicked = true; });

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
  row.appendChild(tx);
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
  d.textContent = 'Yazdığın mesajı bağlı herkes ve karşı bilgisayardaki kişi görür.';
  $('vChat').appendChild(d);
})();
$('vChatForm').onsubmit = (e) => {
  e.preventDefault();
  const text = $('vChatInput').value.trim();
  if (!text || !connected) return;
  send({ t: 'chat', text });
  $('vChatInput').value = '';
};

// ---- işaret ----
const PING_LIFE = 3000, PING_BLINK = 700;
let pings = []; // {x, y, d, c, t0}
function addPing(x, y, d, color, name) {
  pings.push({ x, y, d, c: color || '#3b9eff', n: name, t0: performance.now() });
  if (pings.length > 30) pings.shift();
  inkDirty = true;
}
function drawPings(now) {
  if (!pings.length) return;
  const W = ink.width, H = ink.height;
  const dpr = window.devicePixelRatio || 1;
  for (const p of pings) {
    if (p.d !== inkDisp) continue;
    const t = now - p.t0;
    let a = 1;
    if (t < PING_BLINK) a = Math.floor(t / 110) % 2 === 0 ? 1 : 0.15; // hızlı yanıp sönme
    else if (t > PING_LIFE - 600) a = Math.max(0, (PING_LIFE - t) / 600);
    const pop = t < 160 ? 0.7 + 0.3 * (t / 160) : 1;
    const r = 20 * dpr * pop;
    const x = p.x / 10000 * W, y = p.y / 10000 * H;
    ictx.save();
    ictx.globalAlpha = a;
    ictx.fillStyle = p.c;
    ictx.globalAlpha = a * 0.28;
    ictx.beginPath();
    ictx.arc(x, y, r, 0, Math.PI * 2);
    ictx.fill();
    ictx.globalAlpha = a;
    ictx.strokeStyle = p.c;
    ictx.lineWidth = 3 * dpr;
    ictx.beginPath();
    ictx.arc(x, y, r, 0, Math.PI * 2);
    ictx.stroke();
    if (p.n && t < PING_LIFE - 600) {
      const fs = 11 * dpr;
      ictx.font = `600 ${fs}px system-ui, sans-serif`;
      const tw = ictx.measureText(p.n).width;
      ictx.fillStyle = p.c;
      ictx.fillRect(x + r + 4 * dpr, y - fs, tw + fs, fs * 1.7);
      ictx.fillStyle = p.c === '#ffffff' || p.c === '#ffd60a' ? '#000' : '#fff';
      ictx.fillText(p.n, x + r + 4 * dpr + fs / 2, y + fs * 0.35);
    }
    ictx.restore();
  }
}

// ---- gizlilik, sunum takibi, ekran paylaşımı ----
let following = null; // monitörünü takip ettiğimiz kişi
let presenting = false; // ekranımı toplantıya açtım
let stageWanted = null; // {id, pw, n}
const isStageWindow = () => !!(window.__conn && window.__conn.stage);

function onMeeting(m) {
  switch (m.t) {
    case 'privacy':
      $('privSw').checked = !!m.on;
      $('privBadge').classList.toggle('hidden', !m.on);
      if (m.n) toast(m.on ? `${m.n} gizlilik modunu açtı` : 'Gizlilik modu kapandı');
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
      $('followBadge').title = following ? `${following.n} monitör değiştirince sen de o monitörü görürsün.` : '';
      break;
    case 'stage':
      onStage(m);
      break;
    case 'askpresent':
      if (webMode) { toast(`${m.n || 'Toplantı sahibi'} ekranını göstermeni istiyor (uygulamada çalışır)`); break; }
      $('askText').textContent = `${m.n || 'Toplantı sahibi'} ekranını herkese göstermeni istiyor.`;
      $('askBar').classList.remove('hidden');
      break;
  }
}

$('privSw').onchange = (e) => { send({ t: 'privacy', on: e.target.checked }); };
$('followSw').onchange = (e) => { send({ t: 'follow', on: e.target.checked }); };

async function setPresent(on) {
  if (on) {
    try {
      const r = await fetch('/api/meeting/present', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"on":true}' });
      if (!r.ok) throw new Error((await r.text()).trim());
      const j = await r.json();
      send({ t: 'present', id: j.id, pw: j.pw });
      presenting = true;
      toast('Ekranın toplantıdakilere açıldı');
    } catch (err) { toast(err.message || 'Ekran paylaşılamadı'); return; }
  } else {
    send({ t: 'present', id: '' });
    fetch('/api/meeting/present', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"on":false}' }).catch(() => {});
    presenting = false;
    toast('Ekran paylaşımı bitti');
  }
  $('presentBtn').textContent = presenting ? 'Paylaşımı bitir' : 'Göster';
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
  $('stageText').textContent = `${m.n} ekranını toplantıdakilere gösteriyor.`;
  $('stageBar').classList.remove('hidden');
  $('stageBtn').classList.toggle('hidden', webMode);
  if (webMode) { $('stageText').textContent += ' (İzlemek için Meetdesk uygulaması gerekir.)'; return; }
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
      failed = true;
      if (ws) ws.close();
      window.close();
    }
  };
}

// ---- dosya aktarımı ----
// FILE_WINDOW: karşı taraf onaylamadan yolda olabilecek veri. Ping'i yüksek hızlı bağlantıda
// (200 ms) 4 MB ≈ 160 Mbps'e izin verir; tek dosya bağlantının tamamını kullanır.
const FILE_CHUNK = 48 * 1024, FILE_WINDOW = 4 * 1024 * 1024;
// Fare/klavye komutları dosya parçalarıyla aynı yoldan gider: gönderim kuyruğunda en çok ~30 ms'lik
// dosya verisi bekler (ölçülen hıza göre, 64 KB - 1 MB). Yoksa yavaş bağlantıda her tıklama
// 1 MB'lık kuyruğun arkasında kalır (10 Mbps'te ~0,5 sn gecikme).
const FILE_QUEUE_MIN = 64 * 1024, FILE_QUEUE_MAX = 1024 * 1024;
const sleepMs = (ms) => new Promise((r) => setTimeout(r, ms));
const outgoing = new Map(); // fid -> {file, sent, acked, resolve...}
const incoming = new Map(); // fid -> {name, size, parts, n}
let fseq = 0;

// Aktarım kartı (sol altta): ad, ilerleme çubuğu, MB, hız, kalan süre, sıradakiler, iptal.
let xferQueued = 0; // gönderilmeyi bekleyen dosya sayısı
let xferCancel = null;
function fmtBytes(n) {
  return n >= 1 << 30 ? (n / (1 << 30)).toFixed(1) + ' GB' : n >= 1 << 20 ? (n / (1 << 20)).toFixed(1) + ' MB' : Math.max(1, Math.round(n / 1024)) + ' KB';
}
function fmtLeft(sec) {
  if (!isFinite(sec) || sec <= 0) return '';
  if (sec < 60) return Math.ceil(sec) + ' sn kaldı';
  const m = Math.floor(sec / 60), x = Math.round(sec % 60);
  return m < 60 ? `${m} dk ${x} sn kaldı` : `${Math.floor(m / 60)} sa ${m % 60} dk kaldı`;
}
// x: null (gizle) ya da { dir: 'out'|'in', name, done, total, rate (bayt/ms), cancel }
function xferShow(x) {
  const box = $('xfer');
  if (!x) { box.classList.add('hidden'); xferCancel = null; return; }
  if (!box.firstChild) {
    box.innerHTML = '<div class="xf-top"><span class="xf-title"></span><button type="button" class="xf-x" title="İptal et" aria-label="Aktarımı iptal et">✕</button></div><div class="xf-bar"><i></i></div><div class="xf-sub"></div>';
    box.querySelector('.xf-x').onclick = () => { if (xferCancel) xferCancel(); };
  }
  xferCancel = x.cancel || null;
  const pct = x.total ? Math.min(100, (x.done / x.total) * 100) : 0;
  box.querySelector('.xf-title').textContent = (x.dir === 'out' ? 'Gönderiliyor: ' : 'Alınıyor: ') + x.name;
  box.querySelector('.xf-bar i').style.width = pct.toFixed(1) + '%';
  const parts = [`${fmtBytes(x.done)} / ${fmtBytes(x.total)}`];
  if (x.rate > 0) parts.push(fmtBytes(x.rate * 1000) + '/sn', fmtLeft((x.total - x.done) / x.rate / 1000));
  if (x.dir === 'out' && xferQueued > 0) parts.push(`sırada ${xferQueued} dosya`);
  box.querySelector('.xf-sub').textContent = parts.filter(Boolean).join(' · ');
  box.classList.remove('hidden');
}
// Hız: son ~1 sn'lik kayan ortalama (bayt/ms).
function rateMeter() {
  let rate = 0, at = performance.now(), from = 0;
  return (n) => {
    const now = performance.now();
    if (now - at >= 250) { const r = (n - from) / (now - at); rate = rate ? rate * 0.6 + r * 0.4 : r; at = now; from = n; }
    return rate;
  };
}
function b64(buf) {
  let s = '';
  const u = new Uint8Array(buf);
  for (let i = 0; i < u.length; i += 0x8000) s += String.fromCharCode.apply(null, u.subarray(i, i + 0x8000));
  return btoa(s);
}
function unb64(s) {
  const bin = atob(s);
  const u = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) u[i] = bin.charCodeAt(i);
  return u;
}

// Dosyanın içeriğini gönderir; tamamlandıysa true döner.
async function sendFile(file, extra) {
  if (!connected) return false;
  if (!filesAllowed) { toast('Karşı taraf dosya almayı kapatmış.'); return false; }
  const fid = 'v' + (++fseq);
  const o = { file, sent: 0, acked: -1, err: null, wake: null };
  outgoing.set(fid, o);
  const wait = () => new Promise((r) => { o.wake = r; setTimeout(r, 1000); });
  let rate = 0; // bayt/ms (kayan ortalama)
  const meter = rateMeter();
  const cancel = () => { o.err = 'İptal edildi.'; if (o.wake) o.wake(); };
  send(Object.assign({ t: 'fs', fid, name: file.name, size: file.size }, extra || {}));
  xferShow({ dir: 'out', name: file.name, done: 0, total: file.size, rate: 0, cancel: () => { o.err = 'İptal edildi.'; if (o.wake) o.wake(); } });
  // İlk onay (alıcı hazır) beklenir
  for (let i = 0; i < 30 && o.acked < 0 && !o.err; i++) await wait();
  try {
    if (o.err) throw new Error(o.err);
    if (o.acked < 0) throw new Error('Karşı taraf yanıt vermedi.');
    while (o.sent < file.size) {
      while (o.sent - o.acked > FILE_WINDOW && !o.err && connected) await wait();
      const cap = Math.min(FILE_QUEUE_MAX, Math.max(FILE_QUEUE_MIN, rate * 30));
      while (ws && ws.bufferedAmount > cap && !o.err && connected) await sleepMs(4);
      rate = meter(o.sent);
      if (o.err) throw new Error(o.err);
      if (!connected) throw new Error('Bağlantı koptu.');
      const end = Math.min(o.sent + FILE_CHUNK, file.size);
      const buf = await file.slice(o.sent, end).arrayBuffer();
      send({ t: 'fc', fid, n: o.sent, data: b64(buf) });
      o.sent = end;
      xferShow({ dir: 'out', name: file.name, done: o.sent, total: file.size, rate, cancel });
    }
    send({ t: 'fe', fid });
    for (let i = 0; i < 60 && !o.done && !o.err; i++) await wait();
    if (o.err) throw new Error(o.err);
    toast(`Gönderildi: ${file.name}`);
    return true;
  } catch (err) {
    send({ t: 'fx', fid });
    toast(err.message || 'Dosya gönderilemedi');
    return false;
  } finally {
    outgoing.delete(fid);
    xferShow(null);
  }
}

// Uygulamada gelen dosya bellekte biriktirilmez: 2 MB'lık parçalar hâlinde doğrudan
// İndirilenler/Meetdesk'e yazılır (çok GB'lık dosyada da bellek dolmaz). Diske yazma geride
// kalırsa karşı tarafa onay da bekler (en çok 8 MB yazılmamış veri).
const RECV_FLUSH = 2 * 1024 * 1024, RECV_AHEAD = 8 * 1024 * 1024;
function recvAck(fid, f) {
  const ok = f.stream ? Math.min(f.n, f.written + RECV_AHEAD) : f.n;
  if (ok - f.last >= 256 * 1024) { f.last = ok; send({ t: 'fa', fid, n: ok }); }
}
function recvFail(fid, f, msg) {
  if (f.dead) return;
  f.dead = true;
  incoming.delete(fid);
  inDone(f, false);
  send({ t: 'fx', fid, msg });
  if (f.id) fetch('/api/files/recv/abort?id=' + f.id, { method: 'POST' }).catch(() => {});
  xferShow(null);
  toast(msg);
}
function recvFlush(fid, f) {
  if (!f.bufN) return;
  const parts = f.buf, n = f.bufN;
  f.buf = []; f.bufN = 0;
  f.chain = f.chain.then(async () => {
    if (f.dead) return;
    const r = await fetch('/api/files/recv/append?id=' + f.id, { method: 'POST', body: new Blob(parts) });
    if (!r.ok) throw new Error((await r.text()).trim() || 'Dosya yazılamadı.');
    f.written += n;
    recvAck(fid, f);
  }).catch((e) => recvFail(fid, f, e.message || 'Dosya yazılamadı.'));
}
async function saveIncoming(f) {
  const blob = new Blob(f.parts);
  if (!webMode) {
    try {
      const r = await fetch('/api/files/save?name=' + encodeURIComponent(f.name), { method: 'POST', body: blob });
      if (!r.ok) throw new Error();
      const j = await r.json();
      toast(`Dosya alındı: ${j.name} (İndirilenler/Meetdesk)`);
      return;
    } catch {}
  }
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = f.name;
  document.body.appendChild(a);
  a.click();
  setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 4000);
  toast(`Dosya alındı: ${f.name}`);
}

function onFileMsg(m) {
  switch (m.t) {
    // karşı bilgisayardan gelen dosya
    case 'fs':
      {
        const f = { name: m.name || 'dosya', size: m.size || 0, parts: [], n: 0, last: 0, meter: rateMeter(), stream: !webMode, buf: [], bufN: 0, written: 0, id: '', oid: m.oid || '' };
        const o = f.oid && theirs.get(f.oid);
        if (f.oid) {
          // İstemediğim bir dosya: alınmaz.
          if (!o || o.state !== 'get' || o.size !== f.size) { send({ t: 'fx', fid: m.fid }); break; }
        } else {
          // Eski sürüm doğrudan gönderiyor: "İndir"e basılana kadar onay verilmez (karşı taraf en çok
          // 4 MB gönderip bekler, 60 sn sonra vazgeçer) ve hiçbir şey kaydedilmez.
          f.oid = 'eski-' + m.fid;
          f.hold = [];
          f.at = Date.now();
          theirs.set(f.oid, { name: f.name, size: f.size, state: 'wait', fid: m.fid });
          filesNews(f.name);
        }
        incoming.set(m.fid, f);
        if (!f.hold) startIncoming(m.fid, f);
      }
      break;
    case 'fc': {
      const f = incoming.get(m.fid);
      if (!f) return;
      if (f.hold) {
        f.hold.push(m);
        if (f.hold.length * FILE_CHUNK > 2 * FILE_WINDOW) cancelIncoming(m.fid);
        return;
      }
      const u = unb64(m.data || '');
      f.n += u.length;
      if (f.n > f.size) { recvFail(m.fid, f, 'Dosya bozuk geldi.'); return; }
      if (f.stream) {
        f.buf.push(u); f.bufN += u.length;
        if (f.bufN >= RECV_FLUSH) recvFlush(m.fid, f);
      } else f.parts.push(u);
      recvAck(m.fid, f);
      xferShow({ dir: 'in', name: f.name, done: f.n, total: f.size, rate: f.meter(f.n), cancel: () => cancelIncoming(m.fid) });
      break;
    }
    case 'fe': {
      const f = incoming.get(m.fid);
      if (!f) break;
      if (f.hold) { f.hold.push(m); break; }
      if (!f.stream) {
        if (f.n !== f.size) { recvFail(m.fid, f, 'Dosya eksik geldi.'); break; }
        incoming.delete(m.fid);
        inDone(f, true);
        xferShow(null);
        send({ t: 'fa', fid: m.fid, n: f.n });
        saveIncoming(f);
        break;
      }
      recvFlush(m.fid, f);
      f.chain = f.chain.then(async () => {
        if (f.dead) return;
        if (f.written !== f.size) throw new Error('Dosya eksik geldi.');
        const r = await fetch('/api/files/recv/end?id=' + f.id, { method: 'POST' });
        if (!r.ok) throw new Error((await r.text()).trim() || 'Dosya kaydedilemedi.');
        const j = await r.json();
        incoming.delete(m.fid);
        inDone(f, true);
        xferShow(null);
        send({ t: 'fa', fid: m.fid, n: f.n });
        toast(`Dosya alındı: ${j.name} (İndirilenler/Meetdesk)`);
      }).catch((e) => recvFail(m.fid, f, e.message || 'Dosya kaydedilemedi.'));
      break;
    }
    // benim gönderdiğim dosyanın durumu
    case 'fa': {
      const o = outgoing.get(m.fid);
      if (o) { o.acked = Math.max(o.acked, m.n || 0); if (o.wake) o.wake(); }
      break;
    }
    case 'fd': {
      const o = outgoing.get(m.fid);
      if (o) { o.done = true; if (o.wake) o.wake(); }
      break;
    }
    case 'fx': {
      const o = outgoing.get(m.fid);
      if (o) { o.err = m.msg || 'Dosya gönderilemedi.'; if (o.wake) o.wake(); }
      else if (incoming.has(m.fid)) {
        const f = incoming.get(m.fid);
        f.dead = true;
        incoming.delete(m.fid);
        inDone(f, false);
        if (f.id) fetch('/api/files/recv/abort?id=' + f.id, { method: 'POST' }).catch(() => {});
        xferShow(null);
        toast('Dosya aktarımı iptal edildi.');
      }
      break;
    }
  }
}

function cancelIncoming(fid) {
  const f = incoming.get(fid);
  if (!f) return;
  f.dead = true;
  incoming.delete(fid);
  inDone(f, false);
  send({ t: 'fx', fid });
  if (f.id) fetch('/api/files/recv/abort?id=' + f.id, { method: 'POST' }).catch(() => {});
  xferShow(null);
  toast('Dosya alımı iptal edildi.');
}
async function sendFiles(list) {
  for (let i = 0; i < list.length; i++) {
    xferQueued = list.length - i - 1;
    await sendFile(list[i]);
  }
  xferQueued = 0;
}

// ---- dosya listesi ----
// Dosya seçilince içeriği gitmez: adı ve boyutu karşının listesine düşer, karşı taraf
// "İndir"e basınca gönderilir. Bana sunulanlar da listede bekler (bkz. internal/host/files.go).
const mine = new Map();   // oid -> { file, state: 'wait' | 'send' | 'done' | 'no', msg }
const theirs = new Map(); // oid -> { name, size, state: 'wait' | 'get' | 'done', fid? (eski sürüm) }
let helloWs = null, hostOffers = false, oseq = 0, sendChain = Promise.resolve();

// Her yeni bağlantıda bir kez: liste sıfırlanır, karşı taraf listeyi biliyorsa 'fcap' ile yanıtlar.
function fileHello() {
  if (helloWs === ws) return;
  helloWs = ws;
  hostOffers = false;
  theirs.clear();
  incoming.clear();
  send({ t: 'fcap' });
  renderFiles();
}
function offer(oid, o) { send({ t: 'fo', oid, name: o.file.name, size: o.file.size }); }

function onOffer(m) {
  const o = mine.get(m.oid);
  switch (m.t) {
    case 'fcap':
      hostOffers = true;
      for (const [oid, x] of mine) if (x.state === 'wait' || x.state === 'send') { x.state = 'wait'; offer(oid, x); } // kopup geri geldi
      break;
    case 'fo':
      if (!m.oid || theirs.has(m.oid) || theirs.size >= 300) return;
      theirs.set(m.oid, { name: String(m.name || 'dosya'), size: m.size || 0, state: 'wait' });
      filesNews(m.name);
      break;
    case 'fg':
      if (!o || o.state === 'send') return;
      o.state = 'send';
      sendChain = sendChain.then(async () => {
        if (mine.get(m.oid) !== o || o.state !== 'send') return;
        const at = ws;
        xferQueued = [...mine.values()].filter((x) => x.state === 'send').length - 1;
        const ok = await sendFile(o.file, { oid: m.oid }).catch(() => false);
        if (ok) o.state = 'done';
        else if (at === ws && o.state === 'send') o.state = 'wait';
        renderFiles();
      });
      break;
    case 'fox':
      if (o) {
        if (o.state !== 'done') { o.state = 'no'; o.msg = m.msg || 'Karşı taraf almadı.'; toast(`${o.file.name}: ${o.msg}`); }
      } else if (theirs.has(m.oid)) {
        if (m.msg) toast(m.msg);
        if (theirs.get(m.oid).state !== 'get' || m.msg) theirs.delete(m.oid);
        else theirs.get(m.oid).gone = true; // inen tamamlanır, sonra listeden düşer
      }
      break;
  }
  renderFiles();
}

function startIncoming(fid, f) {
  if (f.stream) {
    f.chain = fetch('/api/files/recv/start?name=' + encodeURIComponent(f.name) + '&size=' + f.size, { method: 'POST' })
      .then(async (r) => { if (!r.ok) throw new Error((await r.text()).trim() || 'Dosya kaydedilemiyor.'); f.id = (await r.json()).id; })
      .catch((e) => recvFail(fid, f, e.message || 'Dosya kaydedilemiyor.'));
  }
  send({ t: 'fa', fid, n: 0 });
  xferShow({ dir: 'in', name: f.name, done: 0, total: f.size, rate: 0, cancel: () => cancelIncoming(fid) });
}

// inDone: gelen dosya bitti ya da yarıda kaldı (kalırsa yeniden indirilebilir; eski sürümde düşer).
function inDone(f, ok) {
  const o = theirs.get(f.oid);
  if (!o) return;
  if (ok) o.state = 'done';
  else if (o.fid || o.gone) theirs.delete(f.oid);
  else o.state = 'wait';
  renderFiles();
}

function getFile(oid) {
  const o = theirs.get(oid);
  if (!o || o.state === 'get' || !connected) return;
  if (o.fid) {
    const f = incoming.get(o.fid);
    if (!f || !f.hold) { theirs.delete(oid); renderFiles(); return; }
    const held = f.hold;
    if (Date.now() - f.at > 55000 && !held.some((m) => m.t === 'fe')) { // karşı taraf vazgeçti
      dropTheirs(oid);
      toast('Dosyanın süresi doldu; karşı taraf yeniden göndersin.');
      return;
    }
    f.hold = null;
    o.state = 'get';
    startIncoming(o.fid, f);
    for (const m of held) onFileMsg(m);
  } else {
    o.state = 'get';
    send({ t: 'fg', oid });
  }
  renderFiles();
}
function dropTheirs(oid) {
  const o = theirs.get(oid);
  if (!o) return;
  for (const [fid, f] of [...incoming]) if (f.oid === oid) cancelIncoming(fid);
  theirs.delete(oid);
  renderFiles();
}
function dropMine(oid) {
  const o = mine.get(oid);
  if (!o) return;
  mine.delete(oid);
  if (o.state === 'send') for (const x of outgoing.values()) if (x.file === o.file) { x.err = 'İptal edildi.'; if (x.wake) x.wake(); }
  if (o.state === 'wait' || o.state === 'send') send({ t: 'fox', oid });
  renderFiles();
}

function offerFiles(list) {
  if (!connected || !list.length) return;
  if (!filesAllowed) { toast('Karşı taraf dosya almayı kapatmış.'); return; }
  if (!hostOffers) { sendFiles(list); return; } // karşıdaki eski sürüm listeyi bilmiyor
  for (const file of list.slice(0, 100)) {
    const oid = 'v' + (++oseq), o = { file, state: 'wait' };
    mine.set(oid, o);
    offer(oid, o);
  }
  if (list.length > 100) toast('Bir seferde en çok 100 dosya eklenir.');
  renderFiles();
  setFiles(true);
}

function filesNews(name) {
  if (!filesOpen()) toast(`Yeni dosya listede: ${name} (Dosya düğmesinden indir)`, 5000);
}
const filesOpen = () => !$('filePanel').classList.contains('hidden');
function setFiles(open) {
  $('filePanel').classList.toggle('hidden', !open);
  document.body.classList.toggle('files-open', open);
  $('fileBtnV').classList.toggle('on', open);
  if (open) setMenu(false);
}
function renderFiles() {
  const item = (name, meta, ...acts) => {
    const li = document.createElement('li');
    li.className = 'recv-item';
    const t = document.createElement('span'), n = document.createElement('span'), s = document.createElement('span');
    t.className = 'recv-text'; n.className = 'recv-name'; s.className = 'recv-meta';
    n.textContent = n.title = name;
    s.textContent = meta;
    t.append(n, s);
    li.append(t, ...acts);
    return li;
  };
  const btn = (text, title, fn, cls) => {
    const b = document.createElement('button');
    b.type = 'button'; b.className = 'small ' + (cls || ''); b.textContent = text; b.title = title;
    b.setAttribute('aria-label', title);
    b.onclick = fn;
    return b;
  };
  $('fpIn').replaceChildren(...[...theirs].map(([oid, o]) => item(o.name,
    fmtBytes(o.size) + (o.state === 'get' ? ' · indiriliyor' : o.state === 'done' ? ' · indirildi' : ''),
    ...(o.state === 'get' ? [] : [btn(o.state === 'done' ? 'Yine indir' : 'İndir', `${o.name} dosyasını indir`, () => getFile(oid), o.state === 'done' ? 'ghost' : '')].filter(() => !(o.fid && o.state === 'done'))),
    btn('✕', 'Listeden kaldır', () => dropTheirs(oid), 'ghost recv-x'))));
  const st = { wait: 'karşının indirmesi bekleniyor', send: 'gönderiliyor', done: 'indirildi' };
  $('fpOut').replaceChildren(...[...mine].map(([oid, o]) => item(o.file.name,
    `${fmtBytes(o.file.size)} · ${o.state === 'no' ? o.msg : st[o.state]}`, btn('✕', 'Listeden kaldır', () => dropMine(oid), 'ghost recv-x'))));
  $('fpInBox').classList.toggle('hidden', !theirs.size);
  $('fpOutBox').classList.toggle('hidden', !mine.size);
  $('fpEmpty').classList.toggle('hidden', theirs.size + mine.size > 0);
  const n = [...theirs.values()].filter((o) => o.state === 'wait').length;
  $('fileBadge').textContent = n > 9 ? '9+' : String(n);
  $('fileBadge').classList.toggle('hidden', !n);
}
$('fileBtnV').onclick = (e) => { e.currentTarget.blur(); setFiles(!filesOpen()); };
$('fileClose').onclick = () => setFiles(false);
$('fileAdd').onclick = () => $('fileInputV').click();
$('fileInputV').onchange = (e) => { offerFiles([...e.target.files]); e.target.value = ''; };
(function viewerDrop() {
  let depth = 0;
  const zone = $('vdrop');
  const hasFiles = (e) => e.dataTransfer && [...e.dataTransfer.types].includes('Files');
  window.addEventListener('dragenter', (e) => { if (!connected || !hasFiles(e)) return; depth++; zone.classList.remove('hidden'); });
  window.addEventListener('dragleave', () => { if (--depth <= 0) { depth = 0; zone.classList.add('hidden'); } });
  window.addEventListener('dragover', (e) => { if (hasFiles(e)) e.preventDefault(); });
  window.addEventListener('drop', (e) => {
    depth = 0;
    zone.classList.add('hidden');
    if (!hasFiles(e)) return;
    e.preventDefault();
    if (connected) offerFiles([...e.dataTransfer.files]);
  });
})();

// Sunum penceresi (başkasının paylaştığı ekran): yalnızca izleme, toplantı araçları gizli.
if (isStageWindow()) document.body.classList.add('stage-view');

// ---- ayarlar: açılır listeler gruplu düğme ----
// Liste gizli kalır (değeri ve onchange'i olduğu gibi çalışır); düğmeler ona yazar. Kod listenin
// değerini değiştirince (sel.value = ...) düğmeler de güncellenir.
(function segmentSelects() {
  const desc = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value');
  for (const sel of document.querySelectorAll('.vset-pop select')) {
    const box = document.createElement('div');
    box.className = 'seg';
    box.setAttribute('role', 'group');
    const sync = () => {
      for (const b of box.children) {
        const o = sel.options[b.dataset.i];
        b.classList.toggle('on', o.selected);
        b.setAttribute('aria-pressed', o.selected ? 'true' : 'false');
        b.disabled = o.disabled;
      }
    };
    [...sel.options].forEach((o, i) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.dataset.i = i;
      b.textContent = o.dataset.s || o.textContent;
      b.title = o.textContent;
      b.onclick = (e) => {
        e.preventDefault();
        if (o.disabled || (o.selected && !box.classList.contains('off'))) return;
        desc.set.call(sel, o.value);
        sync();
        sel.dispatchEvent(new Event('change', { bubbles: true }));
      };
      box.appendChild(b);
    });
    Object.defineProperty(sel, 'value', { configurable: true, get() { return desc.get.call(this); }, set(v) { desc.set.call(this, v); sync(); } });
    sel.addEventListener('change', sync);
    sel.classList.add('has-seg');
    sel.after(box);
    sync();
    box._sync = sync;
  }
})();
