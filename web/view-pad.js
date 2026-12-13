'use strict';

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
      toast(L('Karşı taraf fare/klavye iznini kapattı: oyun kolu kullanılamaz.'));
    }
    return;
  }
  if (!gameAllowed) {
    // Karşı taraf zaten yok sayar; kolu kullanan neden çalışmadığını bilsin (bir kez).
    if (key !== ZERO_KEY && !gp.gameWarn) {
      gp.gameWarn = true;
      toast(L('Oyun kolu yalnızca karşı bilgisayarda oyun modu açıkken çalışır.'));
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
  else if (gp.open) toast(L('Oyun kolu ayrıldı: ekrandaki kol geri geldi.'));
}
function schedulePad() {
  gp.raf = requestAnimationFrame(padPoll);
  gp.poll = setTimeout(padPoll, PAD_POLL);
}
function startPadPoll() { if (!gp.raf && !document.hidden) schedulePad(); }

window.addEventListener('gamepadconnected', (e) => {
  const name = (e.gamepad.id || L('Oyun kolu')).replace(/\s*\(.*$/, '').slice(0, 40);
  toast(e.gamepad.mapping === 'standard'
    ? L("Oyun kolu algılandı: {0}", name)
    : L("Oyun kolu algılandı ({0}) ama düğme düzeni tanınmadı; Xbox ya da PlayStation kolu dene.", name));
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

// ---- titreşim ----
// Oyunun titreşimi (iki motor, 0-255). Kol takılıysa kol, değilse ekran üstü kol açıkken telefon
// titrer. Değer yeni bir mesaja kadar sürer; etkiler kısa süreli olduğu için yenilenir.
const RUM_MS = 400; // bir etkinin süresi; bağlantı koparsa en çok bu kadar sonra durur
const rum = { big: 0, small: 0, timer: 0, on: true, at: 0 };
try { rum.on = localStorage.getItem('rumble') !== '0'; } catch {}
$('rumSw').checked = rum.on;
$('rumSw').onchange = (e) => {
  rum.on = e.target.checked;
  try { localStorage.setItem('rumble', rum.on ? '1' : '0'); } catch {}
  if (!rum.on) onRumble(0, 0);
};
function onRumble(big, small) {
  rum.big = rum.on ? Math.min(255, Math.max(0, big)) / 255 : 0;
  rum.small = rum.on ? Math.min(255, Math.max(0, small)) / 255 : 0;
  rumblePlay();
}
function rumblePlay() {
  clearTimeout(rum.timer);
  rum.timer = 0;
  const on = connected && !document.hidden && (rum.big > 0 || rum.small > 0);
  let pads = 0;
  for (const g of connectedPads()) {
    const a = g.vibrationActuator;
    if (!a || !a.playEffect) continue;
    pads++;
    if (on) {
      a.playEffect('dual-rumble', { duration: RUM_MS + 100, startDelay: 0, strongMagnitude: rum.big, weakMagnitude: rum.small }).catch(() => {});
    } else if (rum.was) (a.reset ? a.reset() : a.playEffect('dual-rumble', { duration: 1, strongMagnitude: 0, weakMagnitude: 0 })).catch(() => {});
  }
  // Telefonun motoru güç ayarı bilmez: güç, aç-kapa oranıyla taklit edilir. Çok hafif titreşim
  // (motor sesi, yol dokusu) sürekli vızıldamasın diye atlanır.
  if (!pads && gp.open && navigator.vibrate) {
    const p = Math.max(rum.big, rum.small * 0.6);
    if (on && p > 0.12) {
      const run = Math.round(12 + 48 * p), gap = Math.round(60 * (1 - p)), pat = [];
      for (let t = 0; t < RUM_MS; t += run + gap) pat.push(run, gap);
      navigator.vibrate(gap ? pat : RUM_MS);
    } else if (rum.was) navigator.vibrate(0);
  }
  rum.was = on;
  if (on) rum.timer = setTimeout(rumblePlay, RUM_MS);
}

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
  { k: 'fill', side: 'c', x: -28, y: 91, s: 9, fill: true, title: L('Ekran oranı (siyah boşluklar)') },
  { k: 'back', side: 'c', x: -14, y: 91, s: 9, t: '◀', bit: XB.back, title: L('Back') },
  { k: 'hide', side: 'c', x: 0, y: 91, s: 9, hide: true, title: L('Kolu gizle') },
  { k: 'start', side: 'c', x: 14, y: 91, s: 9, t: '▶', bit: XB.start, title: L('Start') },
  { k: 'snd', side: 'c', x: 28, y: 91, s: 9, snd: true, title: L('Bilgisayarın sesi (aç/kapat)') },
  { k: 'menu', side: 'c', x: 42, y: 91, s: 9, menu: true, title: L('Menü ve ayarlar') },
];

// placeCtl, bir düğmeyi c'deki yere ve boya koyar (düzenleyici de kullanır: view-padedit.js).
function placeCtl(el, c) {
  const u = (n) => `calc(var(--u) * ${n})`;
  el.style.width = el.style.height = u(c.s);
  el.style.bottom = `calc(${u(c.y - c.s / 2)} + env(safe-area-inset-bottom))`;
  if (c.side === 'l') el.style.left = `calc(${u(c.x - c.s / 2)} + env(safe-area-inset-left))`;
  else if (c.side === 'r') el.style.right = `calc(${u(c.x - c.s / 2)} + env(safe-area-inset-right))`;
  else el.style.left = `calc(50% + ${u(c.x - c.s / 2)})`;
  el.style.setProperty('--k', c.k0 ? c.s / c.k0 : 1); // yazı da düğmeyle birlikte büyür
}

function buildPad() {
  const root = $('gpad');
  for (const c of PAD_LAYOUT) {
    const el = document.createElement('div');
    el.className = 'gp-ctl ' + (c.stick ? 'gp-stick' : 'gp-btn') + ' gp-' + c.k;
    placeCtl(el, c);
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
const RS_HINTS = {
  stick: L('Ekranda normal sağ çubuk durur.'),
  mouse: L('Sağ yarıda parmağını kaydır, fare gibi döner. PC oyunlarında en iyisi.'),
  swipe: L('Sağ yarıda parmağını kaydır, sağ çubuk itilir. Fareyi tanımayan oyunlar için.'),
};
const swiping = () => rsMode === 'swipe' || rsMode === 'mouse';
function applyRsMode() {
  document.body.classList.toggle('rs-swipe', swiping());
  $('rsMode').value = rsMode;
  $('rsSens').value = String(rsSens);
  $('rsSensVal').textContent = rsSens;
  $('rsSensRow').classList.toggle('hidden', !swiping());
  $('rsHint').textContent = RS_HINTS[rsMode];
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
  if (padEditing()) { editDown(e); return; }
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
  if (c.menu) { setTab('game'); setMenu(true); return; } // kol açık kalır; menü üstünde açılır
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
  if (padEditing()) { editMove(e); return; }
  const ptr = gp.ptrs.get(e.pointerId);
  if (!ptr) return;
  e.preventDefault();
  if (ptr.swipe) {
    const list = e.getCoalescedEvents ? e.getCoalescedEvents() : [];
    swipeMove(ptr, list.length ? list[list.length - 1] : e);
  } else if (ptr.stick) stickMove(ptr, e);
}

function padUp(e) {
  if (padEditing()) { editUp(e); return; }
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
  if (!open) endPadEdit(false);
  gp.open = open;
  document.body.classList.remove('pad-phys'); // elle açılınca ekran kolu görünür, gerçek kol kullanılınca gizlenir
  gpadEl.classList.toggle('hidden', !open);
  document.body.classList.toggle('pad-open', open);
  $('padBtn').classList.toggle('on', open);
  if (open) {
    if (document.activeElement === kb) kb.blur();
    if (zoom.s !== 1) { zoom.s = 1; applyZoom(); }
    if (window.matchMedia(L('(orientation: portrait)')).matches) {
      toast(L('Telefonu yatay çevirirsen kol daha rahat kullanılır.'));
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
  $('gameOff').classList.toggle('hidden', on);
  if (!on && gp.open) {
    setPad(false);
    toast(L('Karşı taraf oyun modunu kapattı: oyun kolu kullanılamaz.'));
  }
}

// Karşı taraftan: sanal kol takıldı / takılamadı (ör. ViGEmBus kurulu değil).
function onPadStat(m) {
  if (m.ok) {
    padWarn = '';
    toast(L('Oyun kolu bağlandı: karşı bilgisayarda Xbox 360 kolu olarak görünüyor.'));
  } else {
    padWarn = m.msg || L('Oyun kolu bağlanamadı.');
    toast(padWarn);
  }
  renderWarnings();
}
