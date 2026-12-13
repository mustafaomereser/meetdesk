'use strict';

// ---- panoda resim ve tarayıcıda pano ----
// Resim büyük olabildiği için karşı bilgisayar yalnızca haber verir ('cim'), istenince parça parça
// gönderir ('cimget' -> 'cimd'). Buradan giden resim de aynı parçalarla gider; karşıda panoya
// konunca 'cimok' gelir.
// Uygulamada eşitleme kendiliğindendir. Tarayıcı, panoya ancak dokunma/tuş anında izin verdiği için
// web'de iki düğme vardır; bilgisayar tarayıcısında Ctrl+V de çalışır.

const CIM_CHUNK = 24 * 1024, CIM_MAX = 16 * 1024 * 1024;
let imgOK = false;   // karşı sürüm panoda resmi destekliyor
let lastImg = null;  // en son gelen/giden resmin kimliği (yankıyı önler)
let cimIn = null;    // gelen resim: { h, n, got, parts, t }
let cimAck = null;   // gönderilen resmin sonucu bekleniyor
let webClip = null;  // web: karşıdan gelen son pano içeriği ({ text } ya da { blob })
let wantClip = null; // web: "karşının panosunu al" bekliyor

function onClipImage(m) {
  if (m.t === 'cimok') {
    if (cimAck) cimAck(m.err || '');
    return;
  }
  if (m.t === 'cim') {
    if (webMode) { webClip = null; renderClip(); return; } // istenince alınır
    if ($('clipSync').checked && m.h !== lastImg) send({ t: 'cimget' });
    return;
  }
  if (m.err) { cimIn = null; if (wantClip) wantClip({ err: m.err }); return; }
  if (m.i === 0) cimIn = { h: m.h, n: m.n, got: 0, parts: [] };
  if (!cimIn || cimIn.h !== m.h || cimIn.got !== m.i || m.n > CIM_MAX) { cimIn = null; return; }
  const part = Uint8Array.from(atob(m.data), (c) => c.charCodeAt(0));
  cimIn.parts.push(part);
  cimIn.got += part.length;
  if (wantClip && wantClip.tick) wantClip.tick();
  if (cimIn.got < cimIn.n) return;
  const blob = new Blob(cimIn.parts, { type: 'image/png' });
  lastImg = cimIn.h;
  cimIn = null;
  if (webMode) { onWebClip({ blob }); return; }
  fetch('/api/clipboard/image', { method: 'POST', body: blob }).then(async (r) => {
    if (!r.ok) throw new Error(await r.text());
    toast(L('Karşıda kopyalanan resim panona kondu'));
  }).catch((e) => toast(e.message.trim() || L('Resim panoya konamadı.')));
}

// sendImage: PNG'yi karşı bilgisayarın panosuna koyar; konunca döner, olmazsa hata fırlatır.
async function sendImage(blob) {
  if (blob.size > CIM_MAX) throw new Error('Resim çok büyük; dosya olarak gönder.');
  if (cimAck) throw new Error('Önceki resim hâlâ gönderiliyor.');
  const sock = ws;
  let finish;
  const done = new Promise((res) => { finish = res; });
  cimAck = finish;
  let err = null;
  done.then((e) => { err = e; });
  try {
    for (let i = 0; i < blob.size && err === null; i += CIM_CHUNK) {
      while (ws === sock && sock.bufferedAmount > 256 * 1024) await sleepMs(4);
      if (ws !== sock || !connected) throw new Error('Bağlantı koptu.');
      const buf = await blob.slice(i, i + CIM_CHUNK).arrayBuffer();
      send({ t: 'cimd', n: i, size: blob.size, data: b64(buf) });
    }
    const t = setTimeout(() => finish(L('Karşı bilgisayar yanıt vermedi.')), 15000);
    const e = await done;
    clearTimeout(t);
    if (e) throw new Error(e);
  } finally {
    cimAck = null;
  }
}

// Uygulama: bu bilgisayarda kopyalanan resim.
async function sendLocalImage(hash) {
  lastImg = hash;
  try {
    const r = await fetch('/api/clipboard/image');
    if (!r.ok) return;
    const blob = await r.blob();
    if (blob.size > 2 * 1024 * 1024) toast(L('Kopyaladığın resim karşıya gönderiliyor…'));
    await sendImage(blob);
  } catch (e) { toast(e.message); }
}

// ---- web ----
function renderClip() {
  $('clipPut').disabled = $('clipGet').disabled = !clipAllowed;
  $('clipGet').textContent = webClip ? L('Panoma kopyala') : L('Karşının panosunu al');
  $('clipHint').textContent = clipAllowed
    ? L('Metin ve resim geçer. Koyduktan sonra karşıda yapıştırabilirsin.')
    : L('Karşı taraf pano paylaşımını kapatmış.');
}
function onWebClip(c) {
  webClip = c;
  renderClip();
  if (wantClip) wantClip(c);
}

// Karşıya metin ya da resim koyar.
async function putRemote(c) {
  if (c.text) {
    if (c.text.length > 1000000) throw new Error('Metin çok uzun.');
    lastClip = c.text;
    send({ t: 'clip', text: c.text });
    return L('Metin');
  }
  if (!imgOK) throw new Error('Karşıdaki Meetdesk eski sürüm: resim için güncellenmeli.');
  await sendImage(c.blob.type === 'image/png' ? c.blob : await toPNG(c.blob));
  return L('Resim');
}
async function toPNG(blob) {
  const bmp = await createImageBitmap(blob);
  const c = document.createElement('canvas');
  c.width = bmp.width; c.height = bmp.height;
  c.getContext('2d').drawImage(bmp, 0, 0);
  bmp.close();
  return new Promise((res, rej) => c.toBlob((b) => (b ? res(b) : rej(new Error('Resim okunamadı.'))), 'image/png'));
}

$('clipPut').onclick = async () => {
  try {
    if (!navigator.clipboard || !navigator.clipboard.read) throw new Error('Bu tarayıcı panoyu okutmuyor.');
    let found = null;
    for (const it of await navigator.clipboard.read()) {
      const img = it.types.find((t) => t.startsWith('image/'));
      if (it.types.includes('text/plain')) found = { text: await (await it.getType('text/plain')).text() };
      else if (img) found = { blob: await it.getType(img) };
      if (found && (found.text || found.blob)) break;
    }
    if (!found || !(found.text || found.blob)) throw new Error('Panonda metin ya da resim yok.');
    toast(L("{0} karşının panosuna kondu", await putRemote(found)));
  } catch (e) {
    toast(e.name === 'NotAllowedError' ? L('Pano izni verilmedi.') : e.message);
  }
};

// Tarayıcı panoya yazmaya yalnızca dokunuştan hemen sonra izin verir: içerik geç gelirse düğme
// "Panoma kopyala" olur ve ikinci dokunuşta yazılır.
$('clipGet').onclick = async () => {
  const b = $('clipGet');
  try {
    if (!webClip) {
      b.disabled = true;
      const c = await new Promise((res) => {
        let t = setTimeout(() => res({ err: L('Karşı bilgisayar yanıt vermedi.') }), 8000);
        wantClip = (x) => { clearTimeout(t); res(x); };
        wantClip.tick = () => { clearTimeout(t); t = setTimeout(() => res({ err: L('Aktarım yarıda kaldı.') }), 8000); };
        send({ t: 'cimget' });
      });
      wantClip = null;
      if (c.err) throw new Error(c.err);
    }
    if (webClip.text) await navigator.clipboard.writeText(webClip.text);
    else await navigator.clipboard.write([new ClipboardItem({ 'image/png': webClip.blob })]);
    toast(webClip.text ? L('Metin panona kopyalandı') : L('Resim panona kopyalandı'));
    webClip = null;
  } catch (e) {
    toast(e.name === 'NotAllowedError' ? L('Hazır: kopyalamak için "Panoma kopyala"ya dokun.') : e.message);
  } finally {
    wantClip = null;
    renderClip();
  }
};

// Web'de Ctrl+V: tarayıcının yapıştırma olayından içerik alınır (izin sorulmaz), karşının panosuna
// konur, sonra V gönderilir. Olay gelmezse V olduğu gibi gider.
let webV = null;
function webPaste() {
  if (webV) return;
  const v = webV = { up: false, done: false };
  v.go = () => {
    if (v.done) return;
    v.done = true;
    webV = null;
    send({ t: 'k', c: L('KeyV'), d: true, ch: '' });
    if (v.up) send({ t: 'k', c: L('KeyV'), d: false }); else pressedKeys.add('KeyV');
  };
  v.timer = setTimeout(v.go, 150);
}
document.addEventListener('paste', async (e) => {
  const v = webV;
  if (!v || !e.clipboardData) return;
  clearTimeout(v.timer);
  e.preventDefault();
  const text = e.clipboardData.getData('text/plain');
  const file = [...e.clipboardData.files].find((f) => f.type.startsWith('image/'));
  try {
    if (text || file) await putRemote(text ? { text } : { blob: file });
  } catch (err) { toast(err.message); }
  v.go();
});

// ---- uzaktan uyandırma ----
// Sabit şifreyle bağlanınca karşı bilgisayar uyandırma bilgisini verir; uygulama cihaz listesinde,
// tarayıcı bu sayfanın deposunda saklar.
function saveWake(m) {
  if (!target || !Array.isArray(m.macs)) return;
  if (hubMode) {
    try { localStorage.setItem('wake:' + hubID, JSON.stringify({ macs: m.macs, key: m.key })); } catch {}
  } else if (!webMode && isHubId(target.id)) {
    fetch('/api/wake/save', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: target.id, macs: m.macs, key: m.key }),
    }).catch(() => {});
  }
}
async function hubOnline() {
  const r = await fetch('/status?ids=' + encodeURIComponent(hubID), { cache: 'no-store' });
  return !!(await r.json())[hubID];
}
// Giriş ekranı: cihaz çevrimdışıysa ve bilgisi varsa "Bilgisayarı uyandır" çıkar.
async function offerWake() {
  const b = $('wlWake');
  if (!hubMode || b.disabled) return;
  let w = null;
  try { w = JSON.parse(localStorage.getItem('wake:' + hubID)); } catch {}
  let off = false;
  if (w) { try { off = !(await hubOnline()); } catch {} }
  if (!b.disabled) b.classList.toggle('hidden', !off);
}
$('wlWake').onclick = async () => {
  const b = $('wlWake');
  const label = b.textContent;
  b.disabled = true;
  $('wlErr').textContent = '';
  try {
    const w = JSON.parse(localStorage.getItem('wake:' + hubID));
    const r = await fetch('/wake', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: hubID, key: w.key, macs: w.macs }) });
    const j = await r.json();
    if (!r.ok) throw new Error(j.error || L('Uyandırılamadı.'));
    b.textContent = L('Uyandırılıyor…');
    for (let i = 0; i < 24; i++) {
      await sleepMs(5000);
      if (await hubOnline().catch(() => false)) {
        b.classList.add('hidden');
        toast(L('Bilgisayar uyandı, bağlanabilirsin.'));
        return;
      }
    }
    throw new Error('Bilgisayar uyanmadı. Uyandırma ayarı kapalı olabilir.');
  } catch (e) {
    $('wlErr').textContent = e.message;
  } finally {
    b.disabled = false;
    b.textContent = label;
  }
};
renderClip();
