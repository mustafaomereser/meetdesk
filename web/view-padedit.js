'use strict';

// ---- ekran üstü kolun düzeni ----
// Her düzen yalnızca varsayılandan farkları tutar: { düğme: {x, y, s, off} } (birimler PAD_LAYOUT
// ile aynı). Düzenler bu cihazda saklanır; oyun başına bir tane yapılabilir.

const LAY_MAIN = L('Standart');
const LAY_NAMES = {
  lt: 'LT', lb: 'LB', rb: 'RB', rt: 'RT', up: L('Yukarı'), down: L('Aşağı'), left: L('Sol'), right: L('Sağ'),
  y: 'Y', a: 'A', x: 'X', b: 'B', ls: L('Sol çubuk'), rs: L('Sağ çubuk'), l3: 'L3', r3: 'R3',
  fill: L('Ekran oranı'), back: L('Back'), hide: L('Kolu gizle'), start: L('Start'), snd: L('Ses'), menu: L('Menü'),
};
const LAY_KEEP = new Set(['menu', 'hide']); // gizlenirse koldan çıkılamaz
const LAY_MIN = 6, LAY_MAX = 50;
const lay = { cur: LAY_MAIN, list: { [LAY_MAIN]: {} } };
const ctlEls = Object.fromEntries([...$('gpad').querySelectorAll('.gp-ctl')].map((el) => [el.dataset.k, el]));

(function loadLayouts() {
  let j = null;
  try { j = JSON.parse(localStorage.getItem('padLayouts')); } catch {}
  if (!j || typeof j.list !== 'object' || !j.list) return;
  const num = (v, a, b) => (typeof v === 'number' && isFinite(v) ? Math.min(b, Math.max(a, v)) : undefined);
  for (const [name, d] of Object.entries(j.list)) {
    if (!d || typeof d !== 'object') continue;
    const out = {};
    for (const c of PAD_LAYOUT) {
      const o = d[c.k];
      if (!o) continue;
      out[c.k] = { x: num(o.x, -300, 300) ?? c.x, y: num(o.y, 0, 400) ?? c.y, s: num(o.s, LAY_MIN, LAY_MAX) ?? c.s, off: !!o.off && !LAY_KEEP.has(c.k) };
    }
    lay.list[name] = out;
  }
  if (lay.list[j.cur]) lay.cur = j.cur;
})();
function saveLayouts() { try { localStorage.setItem('padLayouts', JSON.stringify(lay)); } catch {} }

const layOf = (k) => ({ ...padCtl[k], off: false, ...(lay.list[lay.cur][k] || {}), k0: padCtl[k].s });
function applyLayout() {
  for (const k in ctlEls) {
    const c = layOf(k);
    placeCtl(ctlEls[k], c);
    ctlEls[k].classList.toggle('off', c.off);
  }
}
function renderLayouts() {
  const sel = $('padLay');
  sel.textContent = '';
  for (const n of Object.keys(lay.list)) sel.add(new Option(n, n, false, n === lay.cur));
  $('padDelBtn').classList.toggle('hidden', lay.cur === LAY_MAIN);
}
function useLayout(name) {
  lay.cur = name;
  saveLayouts();
  applyLayout();
  renderLayouts();
}
$('padLay').onchange = (e) => { useLayout(e.target.value); e.target.blur(); };
$('padDelBtn').onclick = () => {
  const name = lay.cur;
  delete lay.list[name];
  useLayout(LAY_MAIN);
  toast(L("\"{0}\" düzeni silindi", name));
};
$('padNewBtn').onclick = () => {
  $('padNewForm').classList.toggle('hidden');
  if (!$('padNewForm').classList.contains('hidden')) $('padNewName').focus();
};
$('padNewForm').onsubmit = (e) => {
  e.preventDefault();
  const name = $('padNewName').value.trim().slice(0, 24);
  if (!name) return;
  if (Object.hasOwn(lay.list, name) || name === '__proto__') { toast(L('Bu adda bir düzen var.')); return; }
  lay.list[name] = structuredClone(lay.list[lay.cur]); // açık olan düzenin kopyasıyla başlar
  $('padNewName').value = '';
  $('padNewName').blur();
  $('padNewForm').classList.add('hidden');
  useLayout(name);
  startPadEdit();
};
$('padEditBtn').onclick = () => startPadEdit();

// ---- düzenleyici ----
let edit = null; // { before, sel, drag: {id, k, x, y, cx, cy, u} }
function padEditing() { return !!edit; }

function startPadEdit() {
  setMenu(false);
  if (!gp.open) setPad(true);
  document.body.classList.remove('pad-phys');
  padReset();
  edit = { before: structuredClone(lay.list[lay.cur]), sel: null, drag: null };
  document.body.classList.add('pad-editing');
  $('padEdit').classList.remove('hidden');
  select(null);
}
function endPadEdit(save) {
  if (!edit) return;
  if (!save) lay.list[lay.cur] = edit.before;
  edit = null;
  for (const el of Object.values(ctlEls)) el.classList.remove('sel');
  document.body.classList.remove('pad-editing');
  $('padEdit').classList.add('hidden');
  saveLayouts();
  applyLayout();
}
function select(k) {
  edit.sel = k;
  for (const [n, el] of Object.entries(ctlEls)) el.classList.toggle('sel', n === k);
  const c = k && layOf(k);
  $('peName').textContent = k ? LAY_NAMES[k] + (c.off ? ' (gizli)' : '') : L('Taşımak için sürükle, boyut için dokun');
  $('peMinus').disabled = !k || c.s <= LAY_MIN;
  $('pePlus').disabled = !k || c.s >= LAY_MAX;
  $('peHide').disabled = !k || LAY_KEEP.has(k);
  $('peHide').textContent = c && c.off ? L('Göster') : L('Gizle');
  $('peReset').textContent = k ? L('Sıfırla') : L('Hepsini sıfırla');
}
function change(k, d) {
  const c = layOf(k), r = (v) => Math.round(v * 10) / 10;
  const n = { x: c.x, y: c.y, s: c.s, off: c.off, ...d };
  // Düğme ekranın dışına taşınamaz (bu ekranın ölçüsüne göre; güvenli alan payı dahil).
  const u = unit(), W = innerWidth / u, H = innerHeight / u, h = n.s / 2;
  n.y = Math.min(H - h, Math.max(h, n.y));
  n.x = c.side === 'c' ? Math.min(W / 2 - h, Math.max(h - W / 2, n.x)) : Math.min(W - h, Math.max(h, n.x));
  lay.list[lay.cur][k] = { x: r(n.x), y: r(n.y), s: r(n.s), off: n.off };
  placeCtl(ctlEls[k], layOf(k));
  ctlEls[k].classList.toggle('off', n.off);
}
// unit: 1 birimin (--u) piksel karşılığı; gizli düğmede ölçülemediği için kök değişkenden hesaplanır.
function unit() { return Math.max(3, Math.min(innerHeight / 100, innerWidth * 0.0055)); }

function editDown(e) {
  const el = e.target.closest('.gp-ctl');
  if (edit.drag) return;
  if (!el) { select(null); return; }
  const k = el.dataset.k, c = layOf(k);
  select(k);
  try { gpadEl.setPointerCapture(e.pointerId); } catch {}
  edit.drag = { id: e.pointerId, k, x: e.clientX, y: e.clientY, cx: c.x, cy: c.y, moved: false };
}
function editMove(e) {
  const d = edit.drag;
  if (!d || d.id !== e.pointerId) return;
  const dx = e.clientX - d.x, dy = e.clientY - d.y;
  if (!d.moved && Math.hypot(dx, dy) < 5) return; // dokunup seçerken yerinden oynamasın
  d.moved = true;
  const u = unit();
  change(d.k, { x: d.cx + (padCtl[d.k].side === 'r' ? -dx : dx) / u, y: d.cy - dy / u });
}
function editUp(e) { if (edit.drag && edit.drag.id === e.pointerId) edit.drag = null; }

const resize = (f) => { const k = edit.sel, c = layOf(k); change(k, { s: Math.min(LAY_MAX, Math.max(LAY_MIN, c.s * f)) }); select(k); };
$('peMinus').onclick = () => resize(1 / 1.12);
$('pePlus').onclick = () => resize(1.12);
$('peHide').onclick = () => { const k = edit.sel; change(k, { off: !layOf(k).off }); select(k); };
$('peReset').onclick = () => {
  const k = edit.sel;
  if (k) delete lay.list[lay.cur][k]; else lay.list[lay.cur] = {};
  applyLayout();
  select(k);
};
$('peCancel').onclick = () => endPadEdit(false);
$('peSave').onclick = () => { endPadEdit(true); toast(L("Düzen kaydedildi: {0}", lay.cur)); };
applyLayout();
renderLayouts();
