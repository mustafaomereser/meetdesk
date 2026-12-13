'use strict';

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
  if (sec < 60) return Math.ceil(sec) + L(' sn kaldı');
  const m = Math.floor(sec / 60), x = Math.round(sec % 60);
  return m < 60 ? L("{0} dk {1} sn kaldı", m, x) : L("{0} sa {1} dk kaldı", Math.floor(m / 60), m % 60);
}
// x: null (gizle) ya da { dir: 'out'|'in', name, done, total, rate (bayt/ms), cancel }
function xferShow(x) {
  const box = $('xfer');
  if (!x) { box.classList.add('hidden'); xferCancel = null; return; }
  if (!box.firstChild) {
    box.innerHTML = L('<div class="xf-top"><span class="xf-title"></span><button type="button" class="xf-x" title="İptal et" aria-label="Aktarımı iptal et">✕</button></div><div class="xf-bar"><i></i></div><div class="xf-sub"></div>');
    box.querySelector('.xf-x').onclick = () => { if (xferCancel) xferCancel(); };
  }
  xferCancel = x.cancel || null;
  const pct = x.total ? Math.min(100, (x.done / x.total) * 100) : 0;
  box.querySelector('.xf-title').textContent = (x.dir === 'out' ? L('Gönderiliyor: ') : L('Alınıyor: ')) + x.name;
  box.querySelector('.xf-bar i').style.width = pct.toFixed(1) + '%';
  const parts = [`${fmtBytes(x.done)} / ${fmtBytes(x.total)}`];
  if (x.rate > 0) parts.push(fmtBytes(x.rate * 1000) + '/sn', fmtLeft((x.total - x.done) / x.rate / 1000));
  if (x.dir === 'out' && xferQueued > 0) parts.push(L("sırada {0} dosya", xferQueued));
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
  if (!filesAllowed) { toast(L('Karşı taraf dosya almayı kapatmış.')); return false; }
  const fid = 'v' + (++fseq), at = ws;
  const alive = () => connected && ws === at; // kopup dönüldüyse bu aktarım eski bağlantıda kaldı
  const o = { file, sent: 0, acked: -1, err: null, wake: null };
  outgoing.set(fid, o);
  const wait = () => new Promise((r) => { o.wake = r; setTimeout(r, 1000); });
  let rate = 0; // bayt/ms (kayan ortalama)
  const meter = rateMeter();
  const cancel = () => { o.err = L('İptal edildi.'); if (o.wake) o.wake(); };
  send(Object.assign({ t: 'fs', fid, name: file.name, size: file.size }, extra || {}));
  xferShow({ dir: 'out', name: file.name, done: 0, total: file.size, rate: 0, cancel: () => { o.err = L('İptal edildi.'); if (o.wake) o.wake(); } });
  // İlk onay (alıcı hazır) beklenir
  for (let i = 0; i < 30 && o.acked < 0 && !o.err && alive(); i++) await wait();
  try {
    if (o.err) throw new Error(o.err);
    if (!alive()) throw new Error('Bağlantı koptu.');
    if (o.acked < 0) throw new Error('Karşı taraf yanıt vermedi.');
    while (o.sent < file.size) {
      while (o.sent - o.acked > FILE_WINDOW && !o.err && alive()) await wait();
      const cap = Math.min(FILE_QUEUE_MAX, Math.max(FILE_QUEUE_MIN, rate * 30));
      while (ws && ws.bufferedAmount > cap && !o.err && alive()) await sleepMs(4);
      rate = meter(o.sent);
      if (o.err) throw new Error(o.err);
      if (!alive()) throw new Error('Bağlantı koptu.');
      const end = Math.min(o.sent + FILE_CHUNK, file.size);
      const buf = await file.slice(o.sent, end).arrayBuffer();
      send({ t: 'fc', fid, n: o.sent, data: b64(buf) });
      o.sent = end;
      xferShow({ dir: 'out', name: file.name, done: o.sent, total: file.size, rate, cancel });
    }
    send({ t: 'fe', fid });
    for (let i = 0; i < 60 && !o.done && !o.err && alive(); i++) await wait();
    if (o.err) throw new Error(o.err);
    if (!alive() && !o.done) throw new Error('Bağlantı koptu.');
    toast(L("Gönderildi: {0}", file.name));
    return true;
  } catch (err) {
    if (alive()) send({ t: 'fx', fid });
    toast(err.message || L('Dosya gönderilemedi'));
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
    if (!r.ok) throw new Error((await r.text()).trim() || L('Dosya yazılamadı.'));
    f.written += n;
    recvAck(fid, f);
  }).catch((e) => recvFail(fid, f, e.message || L('Dosya yazılamadı.')));
}
async function saveIncoming(f) {
  const blob = new Blob(f.parts);
  if (!webMode) {
    try {
      const r = await fetch('/api/files/save?name=' + encodeURIComponent(f.name), { method: 'POST', body: blob });
      if (!r.ok) throw new Error();
      const j = await r.json();
      toast(L("Dosya alındı: {0} (İndirilenler/Meetdesk)", j.name));
      return;
    } catch {}
  }
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = f.name;
  document.body.appendChild(a);
  a.click();
  setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 4000);
  toast(L("Dosya alındı: {0}", f.name));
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
      if (f.n > f.size) { recvFail(m.fid, f, L('Dosya bozuk geldi.')); return; }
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
        if (f.n !== f.size) { recvFail(m.fid, f, L('Dosya eksik geldi.')); break; }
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
        if (!r.ok) throw new Error((await r.text()).trim() || L('Dosya kaydedilemedi.'));
        const j = await r.json();
        incoming.delete(m.fid);
        inDone(f, true);
        xferShow(null);
        send({ t: 'fa', fid: m.fid, n: f.n });
        toast(L("Dosya alındı: {0} (İndirilenler/Meetdesk)", j.name));
      }).catch((e) => recvFail(m.fid, f, e.message || L('Dosya kaydedilemedi.')));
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
      if (o) { o.err = m.msg || L('Dosya gönderilemedi.'); if (o.wake) o.wake(); }
      else if (incoming.has(m.fid)) {
        const f = incoming.get(m.fid);
        f.dead = true;
        incoming.delete(m.fid);
        inDone(f, false);
        if (f.id) fetch('/api/files/recv/abort?id=' + f.id, { method: 'POST' }).catch(() => {});
        xferShow(null);
        toast(L('Dosya aktarımı iptal edildi.'));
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
  toast(L('Dosya alımı iptal edildi.'));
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
        if (o.state !== 'done') { o.state = 'no'; o.msg = m.msg || L('Karşı taraf almadı.'); toast(`${o.file.name}: ${o.msg}`); }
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
      .then(async (r) => { if (!r.ok) throw new Error((await r.text()).trim() || L('Dosya kaydedilemiyor.')); f.id = (await r.json()).id; })
      .catch((e) => recvFail(fid, f, e.message || L('Dosya kaydedilemiyor.')));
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
      toast(L('Dosyanın süresi doldu; karşı taraf yeniden göndersin.'));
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
  if (o.state === 'send') for (const x of outgoing.values()) if (x.file === o.file) { x.err = L('İptal edildi.'); if (x.wake) x.wake(); }
  if (o.state === 'wait' || o.state === 'send') send({ t: 'fox', oid });
  renderFiles();
}

function offerFiles(list) {
  if (!connected || !list.length) return;
  if (!filesAllowed) { toast(L('Karşı taraf dosya almayı kapatmış.')); return; }
  if (!hostOffers) { sendFiles(list); return; } // karşıdaki eski sürüm listeyi bilmiyor
  for (const file of list.slice(0, 100)) {
    const oid = 'v' + (++oseq), o = { file, state: 'wait' };
    mine.set(oid, o);
    offer(oid, o);
  }
  if (list.length > 100) toast(L('Bir seferde en çok 100 dosya eklenir.'));
  renderFiles();
  setFiles(true);
}

function filesNews(name) {
  if (!filesOpen()) toast(L("Yeni dosya listede: {0} (Dosya düğmesinden indir)", name), 5000);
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
    fmtBytes(o.size) + (o.state === 'get' ? L(' · indiriliyor') : o.state === 'done' ? L(' · indirildi') : ''),
    ...(o.state === 'get' ? [] : [btn(o.state === 'done' ? L('Yine indir') : L('İndir'), L("{0} dosyasını indir", o.name), () => getFile(oid), o.state === 'done' ? 'ghost' : '')].filter(() => !(o.fid && o.state === 'done'))),
    btn('✕', L('Listeden kaldır'), () => dropTheirs(oid), L('ghost recv-x')))));
  const st = { wait: L('karşının indirmesi bekleniyor'), send: L('gönderiliyor'), done: 'indirildi' };
  $('fpOut').replaceChildren(...[...mine].map(([oid, o]) => item(o.file.name,
    `${fmtBytes(o.file.size)} · ${o.state === 'no' ? o.msg : st[o.state]}`, btn('✕', L('Listeden kaldır'), () => dropMine(oid), L('ghost recv-x')))));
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
