'use strict';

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
  setLbl($('drawBtn'), on ? L('Çizimi bitir') : L('Çiz'));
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
  $('drawBtn').title = on ? L('Çiz ve işaret et: bağlı herkes ve karşı taraf görür') : L('Çizim için karşı tarafın izni gerekiyor: tıklayınca izin istenir');
  if (!on && drawMode) setDrawMode(false);
  if (on && !was && drawAskedAt) {
    drawAskedAt = 0;
    toast(L('Çizim izni verildi'));
    if (connected && !drawMode) setDrawMode(true);
  }
}
$('drawBtn').onclick = (e) => {
  e.currentTarget.blur();
  if (!drawAllowed && !drawMode) {
    if (!connected) return;
    if (Date.now() - drawAskedAt < 10000) { toast(L('İzin bekleniyor…')); return; }
    drawAskedAt = Date.now();
    send({ t: 'askdraw' });
    toast(L('Çizim izni istendi. Karşı taraf onaylayınca çizebilirsin.'));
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

// Kişi çizim rengini kendisi seçtiyse, toplantıdaki rengi varsayılan yapılmaz (renderPeople).
let colorPicked = false;
for (const b of document.querySelectorAll('#inkBar [data-col]')) b.addEventListener('click', () => { colorPicked = true; });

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
