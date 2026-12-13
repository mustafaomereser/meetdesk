'use strict';

const $ = (id) => document.getElementById(id);
let state = null;
Object.defineProperty(window, 'state', { get: () => state });
let showPw = false;

// Viewer penceresi açıldığında bağlantı bilgisini buradan alır (şifre URL'ye yazılmaz).
const pendingConnections = [];
window.takePendingConnection = () => pendingConnections.shift() || null;

async function api(path, body) {
  const r = await fetch('/api/' + path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body || {}),
  });
  if (!r.ok) throw new Error((await r.text()).trim() || r.statusText);
}

// toast: kısa aralıkla gelen bildirimler birbirini silmez, alt alta görünür (en fazla 3).
function toast(msg) {
  const t = $('toast');
  const now = Date.now();
  const keep = t.classList.contains('show') && now - (toast._at || 0) < 2000 ? (toast._lines || []) : [];
  toast._lines = [...keep.filter((x) => x !== msg), msg].slice(-3);
  toast._at = now;
  t.replaceChildren(...toast._lines.map((x) => el('div', 'toast-line', x)));
  t.classList.add('show');
  clearTimeout(toast._t);
  toast._t = setTimeout(() => t.classList.remove('show'), 3200 + (toast._lines.length - 1) * 1200);
}

async function copy(text, what) {
  if (!text) return;
  try {
    await navigator.clipboard.writeText(text);
    toast(what + L(' kopyalandı'));
  } catch {
    toast(L('Kopyalanamadı'));
  }
}

// ---- durum ----

function connectEvents() {
  const es = new EventSource('/api/events');
  es.onmessage = (e) => render(JSON.parse(e.data));
  es.onerror = () => {
    $('tunDot').className = L('dot err');
    $('tunMsg').textContent = L('Uygulamayla bağlantı koptu');
  };
}

const fmtId = (id) => id.replace(/(\d{3})(?=\d)/g, '$1 ');

// Başkasına verilecek ID: sunucu varsa kalıcı ID, yoksa (ya da sunucu yokken) tünel adresi.
function myShownId(s) {
  if (s.hub && s.deviceId && (s.hub === 'online' || !s.id)) return s.deviceId;
  return s.id || (s.hub ? s.deviceId : '') || '';
}

// Dil uygulamanın ayarından gelir (state.lang); sayfa farklı dille açıldıysa bir kez yeniden yüklenir.
function syncLang() {
  if (!state || !state.lang || state.lang === window.LANG) return;
  try {
    localStorage.setItem('lang', state.lang);
    if (localStorage.getItem('lang') !== state.lang || sessionStorage.getItem('langReload') === state.lang) return;
    sessionStorage.setItem('langReload', state.lang);
  } catch { return; }
  location.reload();
}

function render(s) {
  const modeChanged = !state || !!state.hub !== !!s.hub;
  state = s;
  syncLang();
  if (modeChanged) setTimeout(renderPeers, 0);
  $('remoteId').placeholder = s.hub ? '123 456 789' : 'kelime-kelime-kelime';
  // Kalıcı ID (sunucu açıksa) ya da geçici tünel adresi.
  const hubOn = !!s.hub;
  const local = (s.tunnelMsg || '').startsWith('Yerel mod');
  const shown = myShownId(s);
  $('myId').textContent = shown
    ? (/^\d{9}$/.test(shown) ? fmtId(shown) : shown)
    : hubOn ? L('Hazırlanıyor…') : s.tunnel === 'off' ? L('Bağlantı almak için tüneli aç') : L('Hazırlanıyor…');
  $('myId').classList.toggle('off', !shown);
  const tb = $('tunBtn');
  // Sunucu çevrimiçiyken tünel kendiliğinden açılır; düğme yalnızca yedek yol olarak görünür.
  tb.classList.toggle('hidden', local || (hubOn && !!s.deviceId && (s.hub === 'online' || s.hub === 'offline')));
  tb.textContent = s.tunnel === 'off' ? L('Tüneli aç') : L('Tüneli kapat');
  tb.classList.toggle('primary', s.tunnel === 'off' && !hubOn);
  $('idCopy').classList.toggle('hidden', !shown);
  let hint = '';
  if (hubOn && s.hub === 'offline') {
    hint = L('Bağlantılara kapalı. Bağlanılabilmesi için aşağıdaki anahtarı aç.');
  } else if (hubOn && s.deviceId && s.hub === 'online') {
    hint = ''; // her şey yolunda: açıklamaya gerek yok
  } else if (hubOn && s.deviceId) {
    hint = L('Sunucuya ulaşılamıyor; ID ile bağlantı alınamaz. İstersen tüneli açıp geçici adresi ver') +
      (s.id ? ': ' + s.id : '.');
  } else if (hubOn) {
    hint = L('Sunucuya ulaşılamıyor. Geçici adresle bağlantı almak için tüneli aç.');
  }
  $('idHint').textContent = hint;
  const temp = s.tempPass !== false;
  $('myPw').textContent = !temp ? L('Kapalı') : showPw ? s.password : '•'.repeat(s.password.length);
  $('myPw').classList.toggle('pw-off', !temp);
  $('pwOn').classList.toggle('hidden', temp);
  $('myPw').title = temp ? '' : L('Değişken şifre kapalı. Ayarlar > Güvenlik’ten açılır.');
  $('pwActs').classList.toggle('hidden', !temp);
  $('pwChangeRow').classList.toggle('hidden', !temp);
  $('pwShow').textContent = showPw ? L('Gizle') : L('Göster');

  const dot = $('tunDot');
  if (hubOn) {
    dot.className = 'dot ' + (s.hub === 'online' ? 'ok' : s.hub === 'error' ? 'err' : s.hub === 'offline' ? 'off' : 'busy');
    $('tunMsg').textContent = s.hubMsg + (s.tunnel === 'on' ? L(' · bağlantı açık') : s.tunnel === 'starting' ? L(' · bağlantı açılıyor') : '');
  } else {
    dot.className = 'dot ' + (s.tunnel === 'on' ? 'ok' : s.tunnel === 'error' ? 'err' : s.tunnel === 'off' ? 'off' : 'busy');
    $('tunMsg').textContent = s.tunnelMsg;
  }
  $('netPill').title = $('tunMsg').textContent;
  $('vidDot').className = 'dot ' + (s.video === 'on' ? 'ok' : s.video === 'error' ? 'err' : 'busy');
  $('vidMsg').textContent = s.videoMsg;
  $('vidPill').classList.toggle('hidden', s.video === 'on'); // hazırsa üstte yer kaplamasın
  renderSettings(s);

  renderPerms(s.perms || {});
  renderAccess(s);

  renderSessions(s.sessions || []);
  renderMeeting(s);
  renderHide(s);
  renderShareWin(s);

  if (s.pending) {
    $('reqName').textContent = s.pending.name || '';
    $('reqRemote').textContent = '(' + s.pending.remote + ')';
    $('modal').classList.remove('hidden');
  } else {
    $('modal').classList.add('hidden');
  }
}

// macOS izinleri: eksik olan her izin için ayarları açan düğme + yeniden başlatma.
let permsKey = '';
function renderPerms(p) {
  const key = JSON.stringify(p);
  if (key === permsKey) return; // her SSE güncellemesinde düğmeleri yeniden çizme
  permsKey = key;
  const wb = $('warnings');
  wb.innerHTML = '';
  if (!p.needed || (p.screen && p.input)) return;

  const box = document.createElement('div');
  box.className = 'warn';
  const items = [];
  if (!p.screen) items.push(['screen', L('Ekran Kaydı izni yok: karşı taraf pencereleri göremez, sadece masaüstü arka planını görür.')]);
  if (!p.input) items.push(['input', L('Erişilebilirlik izni yok: karşı taraf fare ve klavyeyi kullanamaz.')]);
  for (const [kind, text] of items) {
    const row = document.createElement('div');
    row.style.marginBottom = '6px';
    row.textContent = text + ' ';
    const b = document.createElement('button');
    b.className = 'small';
    b.textContent = kind === 'screen' ? L('Ekran Kaydı ayarını aç') : L('Erişilebilirlik ayarını aç');
    b.onclick = () => api('perm/open', { kind }).catch((e) => toast(e.message));
    row.appendChild(b);
    box.appendChild(row);
  }
  const hint = document.createElement('div');
  hint.textContent = L('Açılan listede Meetdesk\'i aç (anahtarı yak). macOS izni uygulamayı yeniden başlatınca uygular.');
  box.appendChild(hint);
  if (p.canRestart) {
    const actions = document.createElement('div');
    actions.className = 'warn-actions';
    const r = document.createElement('button');
    r.className = L('primary small');
    r.textContent = L('İzinleri verdim, yeniden başlat');
    r.onclick = async () => {
      try {
        await api('restart');
        toast(L('Yeniden başlatılıyor…'));
        setTimeout(() => window.close(), 400);
      } catch (e) {
        toast(e.message);
      }
    };
    actions.appendChild(r);
    box.appendChild(actions);
  }
  wb.appendChild(box);
}

setInterval(() => {
  if (!state) return;
  if (state.pending) {
    const left = Math.max(0, state.pending.expires - Date.now());
    $('reqBar').style.width = (left / 30000) * 100 + '%';
  }
  for (const el of document.querySelectorAll('#sessList [data-since]')) {
    const sec = Math.floor((Date.now() - +el.dataset.since) / 1000);
    const m = Math.floor(sec / 60), x = sec % 60;
    el.textContent = `${m}:${String(x).padStart(2, '0')}`;
  }
}, 250);

// ---- bağlı kişiler (toplantıda birden fazla) ----

function initials(name) {
  const parts = (name || '?').trim().split(/\s+/);
  return ((parts[0] || '?')[0] + (parts.length > 1 ? parts[parts.length - 1][0] : '')).toUpperCase();
}

function avatar(name, color) {
  const a = el('span', 'avatar', initials(name));
  a.style.setProperty('--c', color || '#777b84');
  return a;
}

let sessKey = '';
function renderSessions(list) {
  const n = list.length;
  $('navMeetCount').textContent = n;
  $('ptPeople').textContent = n;
  $('navMeetCount').classList.toggle('hidden', n === 0);
  $('sessionBox').classList.toggle('hidden', n === 0);
  $('meetEmpty').classList.toggle('hidden', n > 0);
  $('sessTitle').textContent = n === 1 ? L('Bağlı olan · 1 kişi') : L("Bağlı olanlar · {0} kişi", n);
  $('kick').textContent = n > 1 ? L('Hepsini çıkar') : L('Bağlantıyı kes');
  const speaking = new Set((state && state.speaking) || []);
  const key = JSON.stringify(list) + '|' + conf.key() + '|' + JSON.stringify(state && state.access) + '|' + [...speaking].join(',');
  if (key === sessKey) return;
  sessKey = key;
  const ul = $('sessList');
  ul.innerHTML = '';
  for (const p of list) {
    const li = el('li', 'person');
    const who = el('div', 'who');
    const nm = el('div', 'who-name', p.name || L('Uzak kullanıcı'));
    const cs = conf.stateOf(p.id);
    if (cs) nm.appendChild(el('span', 'tag ok', cs === 'active' ? 'sesli' : cs === 'incoming' ? L('arıyor') : L('bağlanıyor')));
    const meta = el('div', 'who-meta');
    // Uzak adres (IPv6 çok uzun olabilir) tek satırda kısaltılır; tamamı üzerine gelince görünür.
    const addr = el('span', 'who-addr', p.remote);
    addr.title = p.remote;
    const how = howLabel(p);
    meta.append(addr, document.createTextNode(how ? ` · ${how} · ` : ' · '));
    const t = el('span', 'who-time');
    t.dataset.since = p.since;
    meta.appendChild(t);
    who.append(nm, meta);

    const ctl = el('div', 'ctl-col');
    const toggle = (label, title, checked, disabled, body) => {
      const l = el('label', 'ctl-toggle');
      l.title = title;
      const sw = document.createElement('input');
      sw.type = 'checkbox';
      sw.className = 'switch';
      sw.checked = checked;
      sw.disabled = disabled;
      sw.onchange = () => api('host/session', Object.assign({ id: p.id }, body(sw.checked))).catch((e) => toast(e.message));
      l.append(el('span', '', label), sw);
      return l;
    };
    ctl.append(
      toggle('Kontrol', 'Bu kişi fare ve klavyeyi kullanabilsin mi? Kapalıyken yalnızca izler.', !!p.control && accessOf(p).control, !accessOf(p).control, (v) => ({ control: v })),
      toggle('Çizim', 'Bu kişi ekrana çizebilsin ve işaret edebilsin mi?', !!p.draw, false, (v) => ({ draw: v })),
    );

    const acts = el('div', 'person-acts');
    acts.append(
      smallBtn(L('Ekranını göster'), L('Bu kişiden ekranını toplantıdaki herkese açmasını iste (o onaylar)'), () =>
        api('host/askpresent', { id: p.id, name: $('myName').value.trim() }).then(() => toast(L('İstek gönderildi')), (e) => toast(e.message)), 'ghost'),
      smallBtn(L('Çıkar'), L('Bu kişinin bağlantısını kes'), () => api('host/kick', { id: p.id }), 'ghost'),
    );
    const av = avatar(p.name, p.color);
    if (speaking.has(p.id)) { av.classList.add('speaking'); av.title = L('Konuşuyor'); }
    li.append(av, who, ctl, acts);
    ul.appendChild(li);
  }
  conf.syncSessions(list);
  renderLive(list);
}

// Bağlan sayfasının üstünde: şu an bağlı olanlar (AnyDesk/TeamViewer'daki oturum şeridi gibi).
function renderLive(list) {
  const n = list.length;
  $('liveStrip').classList.toggle('hidden', n === 0);
  if (!n) return;
  const names = list.map((p) => p.name || L('Uzak kullanıcı'));
  $('liveWho').textContent = n === 1 ? L("{0} bağlı", names[0]) : n === 2 ? L("{0} ve {1} bağlı", names[0], names[1]) : L("{0} ve {1} kişi daha bağlı", names[0], n - 1);
  const ctl = list.filter((p) => p.control && accessOf(p).control).length;
  $('liveMeta').textContent = ctl ? (n === 1 ? L(' · fare ve klavyeyi kullanabiliyor') : L(" · {0} kişi fare ve klavyeyi kullanabiliyor", ctl)) : L(' · yalnızca izliyor');
  $('liveMeta').dataset.since = n === 1 ? list[0].since : '';
  const av = $('liveAv');
  av.innerHTML = '';
  for (const p of list.slice(0, 3)) av.appendChild(avatar(p.name, p.color));
  $('liveKick').textContent = n > 1 ? L('Hepsini çıkar') : L('Bağlantıyı kes');
}
$('liveKick').onclick = () => api('host/kick', {}).catch((e) => toast(e.message));
// Ayarlar sekmeli: her sekme kendi kartlarını gösterir (uzun kaydırma yok). Son açılan hatırlanır.
const SET_TABS = ['general', 'security', 'history', 'privacy', 'about'];
function setTab(t) {
  if (t === 'perms') t = 'security'; // eski İzinler sekmesi
  if (!SET_TABS.includes(t)) t = 'general';
  for (const b of document.querySelectorAll('.set-nav [data-tab]')) {
    b.classList.toggle('on', b.dataset.tab === t);
    b.setAttribute('aria-selected', b.dataset.tab === t);
  }
  for (const c of document.querySelectorAll('#page-settings [data-set]')) c.classList.toggle('tab-off', c.dataset.set !== t);
  try { localStorage.setItem('setTab', t); } catch {}
  // Monitör ve pencere listeleri sekme nasıl açılırsa açılsın (hatırlanan sekme, şeritteki etiket) dolsun.
  if (t === 'history') setTimeout(loadHistory, 0);
  if (t === 'security') setTimeout(() => { loadWakeInfo(); loadSecure(); }, 0);
  if (t === 'privacy') setTimeout(() => { loadDisplays(); loadShareWins(); }, 0);
}
for (const b of document.querySelectorAll('.set-nav [data-tab]')) b.onclick = () => setTab(b.dataset.tab);
let savedTab = 'general';
try { savedTab = localStorage.getItem('setTab') || 'general'; } catch {}
setTab(savedTab);

// ---- bağlantı geçmişi ----

const HOW = { fixed: L('sabit şifreyle'), password: L('şifreyle'), request: 'onayla', meeting: L('toplantıdan') };
function fmtDur(ms) {
  const m = Math.round(ms / 60000);
  if (m < 1) return Math.max(1, Math.round(ms / 1000)) + ' sn';
  return m < 60 ? m + ' dk' : Math.floor(m / 60) + ' sa' + (m % 60 ? ' ' + (m % 60) + ' dk' : '');
}
function fmtDay(t) {
  const d = new Date(t), now = new Date();
  const days = Math.round((new Date(now.toDateString()) - new Date(d.toDateString())) / 86400000);
  if (days === 0) return L('Bugün');
  if (days === 1) return L('Dün');
  return d.toLocaleDateString('tr-TR', { day: 'numeric', month: 'long', ...(d.getFullYear() !== now.getFullYear() && { year: 'numeric' }) });
}
let histKey = '';
async function loadHistory() {
  let list;
  try {
    const r = await fetch('/api/history');
    if (!r.ok) return;
    list = await r.json();
  } catch { return; }
  const key = JSON.stringify(list) + new Date().toDateString();
  if (key === histKey) return;
  histKey = key;
  $('histEmpty').classList.toggle('hidden', list.length > 0);
  $('histClear').classList.toggle('hidden', !list.some((h) => !h.live));
  const box = $('histList');
  box.textContent = '';
  for (const h of list) {
    const bad = h.how === 'wrong' || h.how === 'denied';
    const row = el('div', L('row static hist') + (bad ? ' bad' : ''));
    const text = el('span', 'row-text');
    text.append(
      el('span', 'row-title', h.name),
      el('span', 'row-hint', bad
        ? (h.how === 'wrong' ? L('Hatalı şifre') : L('İsteği kabul edilmedi')) + (h.n > 1 ? ` · ${h.n} kez` : '')
        : [h.how === 'fixed' && h.pass ? L("“{0}” şifresiyle", h.pass) : HOW[h.how] || '', h.kind === 'direct' ? L('doğrudan bağlantı') : L('tünel üzerinden')].filter(Boolean).join(' · ')),
    );
    const when = el('span', 'hist-when');
    const hm = (t) => new Date(t).toLocaleTimeString('tr-TR', { hour: '2-digit', minute: '2-digit' });
    when.append(
      el('span', 'hist-date', `${fmtDay(h.start)} ${hm(h.start)}`),
      el('span', 'hist-dur' + (h.live ? ' live' : ''), bad ? 'giremedi' : h.live ? L('şu an bağlı') : h.end ? fmtDur(h.end - h.start) : L('süresi bilinmiyor')),
    );
    row.append(text, when);
    box.appendChild(row);
  }
}
$('histClear').onclick = () => confirmInline($('histList'), L('Bağlantı geçmişi silinsin mi?'), () => api('history/clear', {}).then(loadHistory).catch((e) => toast(e.message)));
setInterval(() => { if (!$('setHistory').classList.contains('tab-off') && $('setHistory').offsetParent) loadHistory(); }, 5000);

// ---- kilit ekranı servisi ----

async function loadSecure() {
  let s;
  try { s = await (await fetch('/api/secure')).json(); } catch { return; }
  $('secureCard').classList.toggle('hidden', !s.supported);
  $('secureState').textContent = !s.installed ? L('Kapalı') : s.outdated ? L('Güncellenmesi gerekiyor') : s.running ? L('Açık') : L('Kurulu ama çalışmıyor');
  const b = $('secureBtn');
  const remove = s.installed && !s.outdated;
  b.textContent = remove ? L('Kaldır') : s.installed ? L('Güncelle') : L('Kur');
  b.classList.toggle('danger', remove);
  b.dataset.on = remove ? '' : '1';
}
$('secureBtn').onclick = async () => {
  const b = $('secureBtn'), on = !!b.dataset.on;
  b.disabled = true;
  b.textContent = on ? L('Kuruluyor…') : L('Kaldırılıyor…');
  try {
    await api('secure', { on });
    toast(on ? L('Kuruldu: kilit ekranı ve UAC uzaktan kullanılabilir.') : L('Servis kaldırıldı.'));
  } catch (e) { toast(e.message); }
  b.disabled = false;
  loadSecure();
};

// ---- uzaktan uyandırma ----

let wakeState = null; // ağ kartı uyandırmaya izin veriyor mu: on | off | '' (bilinmiyor)
async function loadWakeInfo() {
  try { wakeState = (await (await fetch('/api/wake/info')).json()).state; } catch {}
  if (state) renderWake(state);
}
function renderWake(s) {
  $('allowWake').disabled = !s.fixedPassword;
  $('wakeHint').textContent = !s.fixedPassword ? L('Önce sabit şifre ekle: yalnızca sabit şifreyle bağlanmış cihazlar uyandırabilir.')
    : wakeState === 'off' && s.allowWake ? L('Windows\'ta ağ kartının uyandırma izni kapalı görünüyor; aşağıdaki ayarı açman gerekir.')
      : L('Sabit şifreyle bir kez bağlanan cihaz, bu bilgisayar uyurken onu uyandırabilir.');
}
const waking = new Map(); // cihaz ID'si -> sinyalin gönderildiği an
function wakePeer(id, name) {
  waking.set(id, Date.now());
  renderPeers();
  fetch('/api/wake', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id }) }).then(async (r) => {
    const t = await r.text();
    if (!r.ok) throw new Error(t.trim());
    const j = JSON.parse(t);
    toast(j.msg ? L("Sinyal yalnızca bu ağa gönderildi. {0}", j.msg) : L("{0} uyandırılıyor; açılması bir dakika sürebilir.", name));
  }).catch((e) => { waking.delete(id); renderPeers(); toast(e.message); });
}
function checkWaking() {
  for (const [id, t] of waking) {
    const p = peers.find((x) => x.id === id);
    if (p && p.online) { waking.delete(id); toast(L("{0} uyandı, bağlanabilirsin.", p.name || fmtId(id))); } else if (Date.now() - t > 120000) {
      waking.delete(id);
      toast(L("{0} uyanmadı. BIOS ve ağ kartı ayarını denetle.", (p && p.name) || fmtId(id)));
    }
  }
}

// ---- toplantı: sohbet, dosyalar, gizlilik, paylaşılan ekran ----

let chatSeen = 0;
let chatKey = '';
// Bekleyen izin istekleri (ör. çizim): Kişiler/Sohbet/Araçlar sekmelerinin üstünde.
let askKey = '';
function renderAsks(s) {
  const asks = s.asks || [];
  const key = JSON.stringify(asks);
  if (key === askKey) return;
  askKey = key;
  const box = $('askBox');
  box.innerHTML = '';
  for (const a of asks) {
    const b = el('div', 'banner ask');
    const t = el('span', 'ask-text');
    t.append(el('b', '', a.name), document.createTextNode(L(' ekrana çizmek istiyor.')));
    const btns = el('span', 'call-btns');
    btns.append(
      smallBtn(L('Reddet'), '', () => api('host/ask', { id: a.id, kind: a.kind, allow: false }).catch((e) => toast(e.message))),
      smallBtn(L('İzin ver'), '', () => api('host/ask', { id: a.id, kind: a.kind, allow: true }).catch((e) => toast(e.message)), 'primary'),
    );
    b.append(t, el('span', 'spacer'), btns);
    box.appendChild(b);
  }
}

function renderMeeting(s) {
  renderAsks(s);
  $('privacySw').checked = !!s.privacy;
  $('voiceRow').classList.toggle('me-speaking', ((s.speaking) || []).includes(0));
  $('stageBar').classList.toggle('hidden', !s.stage);
  $('stageText').textContent = s.stage ? L("{0} ekranını toplantıdakilere gösteriyor.", s.stage) : '';

  const chat = s.chat || [];
  const ck = chat.length + ':' + (chat.length ? chat[chat.length - 1].ts : 0);
  if (ck !== chatKey) {
    chatKey = ck;
    const box = $('chatList');
    const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
    box.innerHTML = '';
    if (!chat.length) box.appendChild(el('div', 'chat-empty', L('Henüz mesaj yok. Yazdığın mesajı bağlı herkes görür.')));
    let prev = null;
    for (const m of chat) {
      const row = el('div', 'msg' + (m.id === 0 ? ' mine' : ''));
      if (!prev || prev.id !== m.id || m.ts - prev.ts > 120000) {
        const head = el('div', 'msg-head');
        const dot = el('span', 'msg-dot');
        dot.style.background = m.c;
        const time = new Date(m.ts).toLocaleTimeString('tr-TR', { hour: '2-digit', minute: '2-digit' });
        head.append(dot, el('b', '', m.id === 0 ? m.n + ' (sen)' : m.n), el('span', 'msg-time', time));
        row.appendChild(head);
      }
      const mt = row.appendChild(el('div', 'msg-text', m.text));
      mt.translate = false; // kullanıcının yazdığı: arayüz çevirisi dokunmaz
      if (m.id !== 0) ChatTr.apply(mt, m.text);
      box.appendChild(row);
      prev = m;
    }
    if (atBottom || chat.length > chatSeen) box.scrollTop = box.scrollHeight;
    const away = panelMode ? panelTab !== 'chat' : currentPage !== 'meeting';
    if (chat.length > chatSeen && away) {
      const last = chat[chat.length - 1];
      if (last.id !== 0 && chatSeen > 0 && !panelMode) toast(`${last.n}: ${last.text.slice(0, 80)}`);
      if (panelMode) {
        // Panelde okunmamış mesaj sayısı sekmede görünür
        const unread = chat.slice(chatSeen).filter((m) => m.id !== 0).length;
        $('ptChat').textContent = unread > 9 ? '9+' : String(unread);
        $('ptChat').classList.toggle('hidden', unread === 0);
      }
    } else {
      chatSeen = chat.length;
    }
  }

  renderOffers(s.offers || []);
  renderShared(s.shared || []);
  renderTransfers(s.transfers || []);
  renderPanelCall(s);

  const recv = s.received || [];
  $('recvBox').classList.toggle('hidden', !recv.length);
  const rk = JSON.stringify(recv.map((f) => f.path));
  if ($('recvList').dataset.k !== rk) {
    const newest = recv[recv.length - 1];
    if ($('recvList').dataset.k && newest) toast(L("İndirildi: {0}", newest.name));
    $('recvList').dataset.k = rk;
    $('recvList').innerHTML = '';
    for (const f of recv.slice().reverse()) {
      const li = el('li', 'recv-item');
      li.append(el('span', 'recv-name', f.name), el('span', 'recv-meta', `${f.from} · ${fmtSize(f.size)}`));
      li.appendChild(smallBtn(L('Göster'), L('Dosyayı klasörde göster'), () => api('files/reveal', { path: f.path }).catch((e) => toast(e.message)), 'ghost'));
      $('recvList').appendChild(li);
    }
  }
}

// Gelen dosyalar: bağlananların sunduğu, "İndir"e basılmadan inmeyen dosyalar.
let offerSeen = null; // daha önce görülen anahtarlar (yeni düşen dosya bir kez bildirilir)
function renderOffers(list) {
  $('offerBox').classList.toggle('hidden', !list.length);
  const keys = new Set(list.map((f) => f.key));
  const fresh = offerSeen ? list.filter((f) => !offerSeen.has(f.key) && !f.get) : [];
  offerSeen = keys;
  if (fresh.length) toast(fresh.length === 1 ? L("{0} bir dosya gönderiyor: {1}", fresh[0].peer, fresh[0].name) : L("{0} yeni dosya listede", fresh.length));
  $('offerAll').classList.toggle('hidden', list.filter((f) => !f.get).length < 2);
  const k = JSON.stringify(list.map((f) => [f.key, f.get]));
  if ($('offerList').dataset.k === k) return;
  $('offerList').dataset.k = k;
  $('offerList').replaceChildren(...list.map((f) => {
    const li = el('li', 'recv-item');
    li.append(fileText(f.name, `${f.peer} · ${fmtSize(f.size)}`));
    if (f.get) li.append(el('span', 'recv-meta', L('İndiriliyor…')));
    else li.append(smallBtn(L('İndir'), L("{0} dosyasını indir", f.name), () => api('files/accept', { key: f.key }).catch((e) => toast(e.message))));
    li.append(dropBtn(f.get ? L('İndirmeyi iptal et') : L('İndirmeden listeden kaldır'), () => api('files/decline', { key: f.key }).catch((e) => toast(e.message))));
    return li;
  }));
}

function renderShared(list) {
  $('sharedBox').classList.toggle('hidden', !list.length);
  const k = JSON.stringify(list.map((f) => [f.id, f.got]));
  if ($('sharedList').dataset.k === k) return;
  $('sharedList').dataset.k = k;
  $('sharedList').replaceChildren(...list.map((f) => {
    const li = el('li', 'recv-item');
    li.append(fileText(f.name, `${fmtSize(f.size)} · ${f.got ? f.got + L(' kez indirildi') : L('henüz indirilmedi')}`));
    li.append(dropBtn(L('Paylaşmayı bırak'), () => api('files/unshare', { key: f.id }).catch((e) => toast(e.message))));
    return li;
  }));
}

function fileText(name, meta) {
  const t = el('span', 'recv-text');
  const n = el('span', 'recv-name', name);
  n.title = name;
  t.append(n, el('span', 'recv-meta', meta));
  return t;
}
function dropBtn(title, fn) {
  const b = smallBtn('✕', title, fn, 'ghost');
  b.classList.add('recv-x');
  b.setAttribute('aria-label', title);
  return b;
}

// Süren dosya aktarımları: her biri için ilerleme çubuğu, MB ve hız (iki durum arasından).
const xferSeen = new Map(); // key -> { n, t, rate }
function renderTransfers(list) {
  $('xferBox').classList.toggle('hidden', !list.length);
  const ul = $('xferList');
  const keys = new Set(list.map((x) => x.key));
  for (const k of [...xferSeen.keys()]) if (!keys.has(k)) xferSeen.delete(k);
  for (const li of [...ul.children]) if (!keys.has(li.dataset.key)) li.remove();
  for (const x of list) {
    let li = ul.querySelector(`li[data-key="${CSS.escape(x.key)}"]`);
    if (!li) {
      li = el('li', 'xfer-item');
      li.dataset.key = x.key;
      li.innerHTML = '<div class="xi-top"><span class="xi-name"></span><span class="xi-pct"></span></div><div class="xi-bar"><i></i></div><div class="xi-sub"></div>';
      ul.appendChild(li);
    }
    const now = Date.now();
    const prev = xferSeen.get(x.key);
    let rate = prev ? prev.rate : 0;
    if (prev && now - prev.t >= 200 && x.n >= prev.n) {
      const r = (x.n - prev.n) / ((now - prev.t) / 1000);
      rate = rate ? rate * 0.5 + r * 0.5 : r;
    }
    if (!prev || now - prev.t >= 200) xferSeen.set(x.key, { n: x.n, t: now, rate });
    const pct = x.size ? Math.min(100, (x.n / x.size) * 100) : 0;
    li.querySelector('.xi-name').textContent = (x.in ? '↓ ' : '↑ ') + x.name;
    li.querySelector('.xi-pct').textContent = '%' + Math.floor(pct);
    li.querySelector('.xi-bar i').style.width = pct.toFixed(1) + '%';
    const left = rate > 0 ? Math.max(0, (x.size - x.n) / rate) : 0;
    const leftTxt = !rate ? '' : left < 60 ? Math.ceil(left) + L(' sn kaldı') : Math.floor(left / 60) + ' dk ' + Math.round(left % 60) + L(' sn kaldı');
    li.querySelector('.xi-sub').textContent = [(x.in ? x.peer + L(' gönderiyor') : x.peer + L(' kişisine')), `${fmtSize(x.n)} / ${fmtSize(x.size)}`, rate ? fmtSize(rate) + '/sn' : '', leftTxt].filter(Boolean).join(' · ');
  }
}

function fmtSize(n) {
  if (n < 1024) return n + ' B';
  if (n < 1 << 20) return (n / 1024).toFixed(0) + ' KB';
  if (n < 1 << 30) return (n / (1 << 20)).toFixed(1) + ' MB';
  return (n / (1 << 30)).toFixed(2) + ' GB';
}

$('chatForm').onsubmit = async (e) => {
  e.preventDefault();
  const text = $('chatInput').value.trim();
  if (!text) return;
  try {
    await api('chat', { text, name: $('myName').value.trim() });
    $('chatInput').value = '';
  } catch (err) { toast(err.message); }
};

// ---- programları / pencereleri gizle ----
let hideOpen = false;
const ruleKey = (exe, title) => (exe || '') + '|' + (title || '').toLowerCase();
function hiddenKeys() { return new Set(((state && state.hiddenApps) || []).map((h) => ruleKey(h.exe, h.title))); }
function exeLabel(exe) { return exe.replace(/\.exe$/i, ''); }
function hideSwitch(rule, on) {
  const sw = document.createElement('input');
  sw.type = 'checkbox';
  sw.className = 'switch';
  sw.checked = on;
  sw.onchange = () => api('hide', Object.assign({ on: sw.checked }, rule)).then(() => setTimeout(loadHideApps, 150), (e) => { toast(e.message); sw.checked = !sw.checked; });
  return sw;
}
function hideRow(title, hint, rule, on, cls) {
  const row = el('label', 'row ' + (cls || ''));
  const tx = el('span', 'row-text');
  const t = el('span', 'row-title', title);
  t.title = title;
  tx.append(t);
  if (hint) tx.append(el('span', 'row-hint', hint));
  row.append(tx, hideSwitch(rule, on));
  return row;
}
async function loadHideApps() {
  const box = $('hideApps');
  let wins = [];
  try { wins = await (await fetch('/api/hide/apps')).json(); } catch {}
  const keys = hiddenKeys();
  const groups = new Map();
  for (const w of wins) { if (!groups.has(w.exe)) groups.set(w.exe, []); groups.get(w.exe).push(w.title); }
  const frag = document.createDocumentFragment();
  for (const [exe, titles] of groups) {
    const all = keys.has(ruleKey(exe, ''));
    const g = el('div', 'hide-group');
    g.appendChild(hideRow(exeLabel(exe), titles.length > 1 ? L("Programın {0} penceresinin tümü", titles.length) : L('Programın tüm pencereleri'), { exe, name: exeLabel(exe) }, all, 'hide-prog'));
    for (const t of titles) {
      const r = hideRow(t, L('Yalnızca bu pencere'), { exe, title: t, name: t }, all || keys.has(ruleKey(exe, t)), 'hide-win');
      if (all) r.querySelector('input').disabled = true;
      g.appendChild(r);
    }
    frag.appendChild(g);
  }
  // Listede olup şu an açık olmayanlar (başlık kuralları üstte kelime olarak görünür)
  for (const h of (state.hiddenApps || [])) {
    if (!h.exe) continue;
    if (groups.has(h.exe) && (!h.title || groups.get(h.exe).some((t) => t.toLowerCase() === h.title.toLowerCase()))) continue;
    frag.appendChild(hideRow(h.name, (h.title ? exeLabel(h.exe) + ' penceresi' : L('Program')) + L(' · şu an açık değil'), { exe: h.exe, title: h.title || '', name: h.name }, true));
  }
  box.innerHTML = '';
  box.appendChild(frag);
  if (!box.children.length) box.appendChild(el('div', 'row static muted', L('Açık pencere bulunamadı.')));
  renderHideWords();
}
function renderHideWords() {
  const box = $('hideWords');
  box.innerHTML = '';
  for (const h of ((state && state.hiddenApps) || [])) {
    if (h.exe) continue;
    const chip = el('span', 'chip', `“${h.title}”`);
    const x = el('button', 'chip-x', '×');
    x.type = 'button';
    x.title = L('Kaldır');
    x.onclick = () => api('hide', { title: h.title, on: false }).then(() => setTimeout(loadHideApps, 150), (e) => toast(e.message));
    chip.appendChild(x);
    box.appendChild(chip);
  }
}
$('hideWordForm').onsubmit = (e) => {
  e.preventDefault();
  const v = $('hideWord').value.trim();
  if (!v) return;
  api('hide', { title: v, name: v, on: true }).then(() => { $('hideWord').value = ''; setTimeout(loadHideApps, 150); }, (err) => toast(err.message));
};
function openHide() {
  hideOpen = true;
  $('hideModal').classList.remove('hidden');
  loadHideApps();
  setTimeout(() => $('hideWord').focus(), 0);
}
function closeHide() { hideOpen = false; $('hideModal').classList.add('hidden'); }
$('hidePick').onclick = openHide;
$('hidePick2').onclick = openHide;
$('hideRefresh').onclick = loadHideApps;
$('hideDone').onclick = closeHide;
$('hideModal').onclick = (e) => { if (e.target === $('hideModal')) closeHide(); };
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && hideOpen) closeHide(); });
let hideKey = '';
// ---- paylaşılan alan: monitörler, tek pencere ----
let dispKey = '';
async function loadDisplays() {
  let list = [];
  try { list = await (await fetch('/api/displays')).json(); } catch { return; }
  const key = JSON.stringify(list);
  if (key === dispKey) return;
  dispKey = key;
  const box = $('dispChecks');
  box.innerHTML = '';
  for (const d of list) {
    const l = el('label', 'chk');
    l.title = L("{0}. monitör · {1}×{2}{3}", d.n, d.w, d.h, d.primary ? L(' · ana monitör') : '');
    const c = document.createElement('input');
    c.type = 'checkbox'; c.checked = d.on;
    c.onchange = () => api('displays', { key: d.key, on: c.checked }).catch((e) => { toast(e.message); c.checked = !c.checked; });
    l.append(c, el('span', '', `${d.n}. ${d.w}×${d.h}`));
    box.appendChild(l);
  }
}
async function loadShareWins() {
  let wins = [];
  try { wins = await (await fetch('/api/hide/apps')).json(); } catch {}
  const sel = $('shareWinSel');
  const prev = sel.value;
  sel.innerHTML = '';
  const o0 = document.createElement('option');
  o0.value = ''; o0.textContent = wins.length ? L('Pencere seç…') : L('Açık pencere yok');
  sel.appendChild(o0);
  for (const w of wins) {
    const o = document.createElement('option');
    o.value = String(w.id);
    o.dataset.exe = w.exe;
    o.textContent = `${w.title} · ${exeLabel(w.exe)}`;
    sel.appendChild(o);
  }
  if ([...sel.options].some((o) => o.value === prev)) sel.value = prev;
}
$('shareWinSel').addEventListener('focus', loadShareWins);
$('shareWinSel').addEventListener('pointerdown', () => { if ($('shareWinSel').options.length <= 1) loadShareWins(); });
$('shareWinGo').onclick = () => {
  const o = $('shareWinSel').selectedOptions[0];
  if (!o || !o.value) { toast(L('Önce paylaşılacak pencereyi seç.')); return; }
  api('sharewin', { id: Number(o.value), exe: o.dataset.exe || '' })
    .then(() => toast(L('Artık yalnızca bu pencere paylaşılıyor.')))
    .catch((e) => { toast(e.message); loadShareWins(); });
};
$('shareWinStop').onclick = () => api('sharewin', { id: 0 }).then(() => toast(L('Bütün ekran paylaşılıyor.'))).catch((e) => toast(e.message));
function renderShareWin(s) {
  document.body.classList.toggle('no-sharewin', !s.shareWinOk);
  const w = s.shareWin;
  $('shareWinPick').classList.toggle('hidden', !!w);
  $('shareWinStop').classList.toggle('hidden', !w);
  $('shareWinHint').textContent = !w
    ? L('Seçtiğin pencere dışında her yer karartılır. Pencereyi taşırsan görüntü onu izler.')
    : w.alive ? L("Paylaşılıyor: {0}. Ekranın geri kalanı karartılıyor.", w.title || exeLabel(w.exe))
      : L('Paylaşılan pencere kapandı: bağlananlar şu an hiçbir şey görmüyor. Yeni pencere seçmek için önce bütün ekrana dön.');
  $('shareWinRow').classList.toggle('warn-row', !!w && !w.alive);
  const pill = $('shareWinPill');
  if (pill) {
    pill.classList.toggle('hidden', !w);
    if (w) pill.textContent = w.alive ? L("Yalnızca bu pencere: {0}", w.title || exeLabel(w.exe)) : L('Paylaşılan pencere kapandı');
  }
}
window.addEventListener('focus', () => { dispKey = ''; loadDisplays(); });
loadDisplays();

function renderHide(s) {
  if (document.activeElement !== $('hideSelf')) $('hideSelf').checked = !s.showSelf;
  document.body.classList.toggle('no-hide', !s.hideSupported);
  const list = s.hiddenApps || [];
  const nm = (h) => h.exe ? h.name : `“${h.title}”`;
  $('hideHint').textContent = list.length
    ? (list.length === 1 ? L("{0} bağlananlara karartılıyor.", nm(list[0])) : L("{0} ve {1} tane daha bağlananlara karartılıyor.", nm(list[0]), list.length - 1))
    : L('Seçtiğin programlar ve pencereler bağlananlara karartılmış görünür; sen normal görürsün.');
  $('hidePick').textContent = list.length ? L('Düzenle') : L('Seç');
  const key = JSON.stringify(list);
  if (key === hideKey) return;
  hideKey = key;
  const box = $('hideList');
  box.innerHTML = '';
  for (const h of list) {
    const row = el('div', 'row static hide-row');
    const tx = el('span', 'row-text');
    const what = !h.exe ? L("Başlığında “{0}” geçen bütün pencereler", h.title) : h.title ? `${exeLabel(h.exe)} · bu pencere` : L("{0} · programın tüm pencereleri", exeLabel(h.exe));
    tx.append(el('span', 'row-title', h.exe ? h.name : `“${h.title}”`), el('span', 'row-hint', what));
    const rule = { exe: h.exe, title: h.title || '' };
    const set = (body) => api('hide', Object.assign({}, rule, body)).catch((e) => { toast(e.message); hideKey = ''; if (state) renderHide(state); });
    // Görünmesin: karartılır (karartılan tıklanamaz da). Kaldırılırsa görünür, yalnızca tıklanamaz.
    const chk = (label, title, checked, disabled, onChange) => {
      const l = el('label', 'chk');
      l.title = title;
      const c = document.createElement('input');
      c.type = 'checkbox'; c.checked = checked; c.disabled = disabled;
      c.onchange = () => onChange(c.checked);
      l.append(c, el('span', '', label));
      return l;
    };
    const checks = el('span', 'hide-checks');
    checks.append(
      chk(L('Görünmesin'), L('Bağlananlara karartılmış gider'), !h.show, false, (v) => set({ on: true, show: !v })),
      chk(L('Tıklanamasın'), h.show ? L('Bağlanan kişi görür ama tıklayamaz, yazamaz. Kaldırırsan program listeden çıkar.') : L('Görünmeyen programa tıklanamaz'), true, !h.show,
        (v) => { if (!v) set({ on: false }).then(() => toast(L('Listeden çıkarıldı: bağlananlar görür ve kullanabilir'))); }),
    );
    row.append(tx, checks, smallBtn(L('Kaldır'), L('Listeden çıkar: bağlananlar görür ve kullanabilir'), () => api('hide', { exe: h.exe, title: h.title || '', on: false }).catch((e) => toast(e.message)), 'ghost'));
    box.appendChild(row);
  }
  box.classList.toggle('hidden', !list.length);
  $('hideEmpty').classList.toggle('hidden', !!list.length);
}

$('hideSelf').onchange = (e) => api('settings', { showSelf: !e.target.checked }).catch((err) => { toast(err.message); e.target.checked = !e.target.checked; });
$('privacySw').onchange = (e) => api('host/privacy', { on: e.target.checked }).catch((err) => { toast(err.message); e.target.checked = !e.target.checked; });
$('stageStop').onclick = () => api('host/stagestop').catch((e) => toast(e.message));
$('offerAll').onclick = (e) => { e.preventDefault(); api('files/accept', { key: '' }).catch((err) => toast(err.message)); };
$('recvFolder').onclick = (e) => { e.preventDefault(); api('files/reveal', {}).catch((err) => toast(err.message)); };

async function sendFiles(files) {
  let ok = 0;
  for (const f of files) {
    try {
      const r = await fetch('/api/files/send?name=' + encodeURIComponent(f.name), { method: 'POST', body: f });
      if (!r.ok) throw new Error((await r.text()).trim());
      ok++;
    } catch (err) { toast(err.message || L('Dosya paylaşılamadı')); }
  }
  if (ok) toast(ok === 1 ? L('Dosya bağlananların listesinde.') : L("{0} dosya bağlananların listesinde.", ok));
}
$('fileBtn').onclick = () => $('fileInput').click();
$('fileInput').onchange = (e) => { sendFiles([...e.target.files]); e.target.value = ''; };
(function dragDrop() {
  let depth = 0;
  const zone = $('dropZone');
  const active = () => state && (state.sessions || []).length > 0;
  document.addEventListener('dragenter', (e) => {
    if (!active() || !e.dataTransfer || ![...e.dataTransfer.types].includes('Files')) return;
    depth++;
    zone.classList.remove('hidden');
  });
  document.addEventListener('dragleave', () => { if (--depth <= 0) { depth = 0; zone.classList.add('hidden'); } });
  document.addEventListener('dragover', (e) => { if (active()) e.preventDefault(); });
  document.addEventListener('drop', (e) => {
    depth = 0;
    zone.classList.add('hidden');
    if (!active() || !e.dataTransfer || !e.dataTransfer.files.length) return;
    e.preventDefault();
    sendFiles([...e.dataTransfer.files]);
  });
})();

// ---- bu bilgisayar ----

$('tunBtn').onclick = () => api('host/tunnel', { value: state.tunnel === 'off' }).catch((e) => toast(e.message));
$('idCopy').onclick = () => copy(state && myShownId(state), 'ID');
$('pwOn').onclick = () => api('settings', { tempPass: true }).then(() => toast(L('Değişken şifre açıldı'))).catch((e) => toast(e.message));
$('pwCopy').onclick = () => copy(state && state.password, L('Şifre'));
$('pwShow').onclick = () => { showPw = !showPw; if (state) render(state); };
$('pwNew').onclick = () => api('host/password', {}).then(() => toast(L('Yeni şifre üretildi'))).catch((e) => toast(e.message));
$('pwEdit').onclick = () => {
  $('pwForm').classList.remove('hidden');
  $('pwInput').value = '';
  $('pwInput').focus();
};
// "Diğer seçenekler" açık bırakıldıysa açık gelir.
try { $('moreOpts').open = localStorage.getItem('moreOpts') === '1'; } catch {}
$('moreOpts').addEventListener('toggle', () => { try { localStorage.setItem('moreOpts', $('moreOpts').open ? '1' : '0'); } catch {} });
$('pwCancel').onclick = () => $('pwForm').classList.add('hidden');
$('pwForm').onsubmit = async (e) => {
  e.preventDefault();
  try {
    await api('host/password', { password: $('pwInput').value });
    $('pwForm').classList.add('hidden');
    toast(L('Şifre değiştirildi'));
  } catch (err) {
    toast(err.message);
  }
};
$('kick').onclick = () => api('host/kick', {});
$('inkClear').onclick = () => api('host/inkclear').then(() => toast(L('Çizimler silindi'))).catch((e) => toast(e.message));

// ---- ayarlar ----

const SWITCHES = ['online', 'passwordOnly', 'tempPass', 'autoStart', 'onlineAtStart', 'allowBrowser', 'concurrent', 'gameMode', 'allowWake'];
for (const k of SWITCHES) {
  $(k).onchange = (e) => api('settings', { [k]: e.target.checked }).catch((err) => { toast(err.message); if (state) render(state); });
}
// Değişken şifreyi kapatmak o şifreyle bağlı olanları düşürür: önce sorulur.
$('tempPass').onchange = (e) => {
  const on = e.target.checked;
  const save = () => api('settings', { tempPass: on }).catch((err) => { toast(err.message); if (state) render(state); });
  const n = ((state || {}).sessions || []).filter((p) => p.how === 'password').length;
  if (on || !n) { save(); return; }
  e.target.checked = true;
  askConfirm(L('Değişken şifre kapatılsın mı?'), L("Bu şifreyle şu an bağlı {0} kişinin bağlantısı kesilir. Sabit şifreyle ya da onayla gelenler etkilenmez.", n), L('Kapat ve bağlantıyı kes'),
    () => { $('tempPass').checked = false; save(); });
};

// ---- şifreler ve yetkiler (Ayarlar > Güvenlik) ----
// [anahtar, ad, açıklama, yalnızca Windows, kısa ad]
const PERMS = [
  ['control', L('Fare ve klavye'), L('Kapalıyken yalnızca izler.'), false, L('fare ve klavye')],
  ['clipboard', L('Pano paylaşımı'), L('Kopyalanan metin ve resim iki tarafa da geçer.'), false, 'pano'],
  ['files', L('Dosya gönderme'), L("Sen İndir'e basınca İndirilenler/Meetdesk klasörüne iner."), false, 'dosya'],
  ['autoFiles', L('Dosyaları sormadan indir'), L('Bilgisayarın başında kimse yokken dosya atabilmek için.'), false, L('sormadan indirme')],
  ['draw', L('Ekrana çizim ve işaret etme'), L('Kapalıyken çizmek için izin ister.'), false, L('çizim')],
  ['lock', L('Kilit ekranı ve yönetici onayı'), L('PIN ekranını ve UAC onayını görür; fare ve klavye izni de varsa kullanır. Kilit ekranı servisi kurulu olmalı.'), true, L('kilit ekranı')],
  ['hidden', L('Gizlenen programlar'), L('Gizlilik sekmesinde gizlediğin ya da tıklanamaz yaptığın programları görür ve kullanır. Meetdesk yine kapalıdır.'), true, L('gizlenen programlar')],
];
const NO_REQUEST = ['lock', 'hidden']; // şifresiz gelene verilemez

function permSummary(p, how) {
  p = p || {};
  const on = PERMS.filter(([k, , , win]) => p[k] && !(how === 'request' && NO_REQUEST.includes(k)) && (!win || !document.body.classList.contains('no-hide'))).map((x) => x[4]);
  if (!on.length) return L('Yalnızca izler.');
  const t = on.join(', ');
  return (p.control ? '' : L('İzler; ')) + t.charAt(0).toUpperCase() + t.slice(1) + '.';
}

let passKey = '';
function renderAccess(s) {
  const ac = s.access || {};
  const temp = s.tempPass !== false;
  $('sumPassword').textContent = temp
    ? L('Bağlan sayfasında yazan şifre. ') + permSummary(ac.password, 'password')
    : (!(s.passwords || []).length && s.passwordOnly
      ? L('Kapalı. Dikkat: sabit şifre de yok ve şifresiz istek kapalı; şu an kimse bağlanamaz.')
      : L('Kapalı; bu şifreyle kimse bağlanamaz. Sabit şifreyle ya da onayınla girilir.'));
  $('editPassword').classList.toggle('hidden', !temp);
  $('sumRequest').textContent = L('Senin onayınla gelenler ve toplantıya katılanlar. ') + permSummary(ac.request, 'request');
  const list = s.passwords || [];
  $('passRows').classList.toggle('hidden', !list.length);
  $('passEmpty').classList.toggle('hidden', !!list.length);
  $('passAddBtn').classList.toggle('hidden', !list.length); // boşken tek düğme: kutudaki
  const who = [...list.filter((p) => (p.perms || {}).hidden).map((p) => `“${p.name}”`), ...((ac.password || {}).hidden ? [L('değişken şifre')] : [])];
  $('hideWho').textContent = who.length
    ? L("Bunlar şu şifrelerle girenlere uygulanmaz: {0}.", who.join(', '))
    : L('Güvendiğin bir şifreye istisna tanımak için: Güvenlik > Şifreler ve yetkiler > Yetkileri düzenle > Gizlenen programlar.');
  const key = JSON.stringify(list);
  if (key === passKey) return;
  passKey = key;
  const box = $('passList');
  box.textContent = '';
  for (const p of list) {
    const row = el('div', 'row static pass-row');
    const tx = el('span', 'row-text');
    tx.append(el('span', 'row-title', p.name), el('span', 'row-hint', permSummary(p.perms, 'fixed')));
    const acts = el('span', 'row-acts');
    acts.append(
      smallBtn(L('Yetkileri düzenle'), L('Bu şifrenin yetkileri, adı ve şifresi'), () => openAccess({ how: 'fixed', pass: p.id })),
      smallBtn(L('Sil'), L('Bu şifreyle artık girilemez'), () => askConfirm(`“${p.name}” silinsin mi?`,
        L('Bu şifreyle artık bağlanılamaz. Şu an bu şifreyle bağlı olanların fazladan yetkileri hemen düşer.'), L('Sil'),
        () => api('passwords', { op: 'remove', id: p.id }).then(() => toast(L('Şifre silindi')), (e) => toast(e.message))), 'danger'),
    );
    row.append(tx, acts);
    box.append(row);
  }
}
// accessOf: bağlı kişinin girdiği yolun izinleri (bkz. app/access.go).
function accessOf(p) {
  const s = state || {};
  if (p.how === 'fixed') {
    const fp = (s.passwords || []).find((x) => x.id === p.pass);
    if (fp) return fp.perms || {};
  }
  return (p.how === 'fixed' || p.how === 'password' ? (s.access || {}).password : (s.access || {}).request) || {};
}
function howLabel(p) {
  if (p.how === 'fixed') {
    const fp = ((state || {}).passwords || []).find((x) => x.id === p.pass);
    return fp ? L("“{0}” şifresi", fp.name) : L('silinen şifre');
  }
  return { password: L('değişken şifre'), request: L('şifresiz'), meeting: L('toplantı') }[p.how] || '';
}

// permChecks: yetki seçimleri. kind: 'rows' (pencerede, açıklamalı) ya da 'chips' (ekleme formunda).
function permChecks(box, perms, how, kind) {
  box.textContent = '';
  for (const [k, title, hint, win] of PERMS) {
    const locked = how === 'request' && NO_REQUEST.includes(k); // görünür ama açılamaz
    if (locked && kind === 'chips') continue;
    const c = document.createElement('input');
    c.type = 'checkbox';
    c.dataset.key = k;
    c.checked = !!(perms || {})[k];
    if (kind === 'chips') {
      const l = el('label', 'perm-chip' + (win ? ' perm-win' : ''));
      l.title = hint;
      l.append(c, el('span', '', title));
      box.append(l);
      continue;
    }
    c.className = 'switch';
    const l = el('label', 'row' + (win ? ' perm-win' : '') + (locked ? ' perm-locked' : ''));
    const tx = el('span', 'row-text');
    tx.append(el('span', 'row-title', title), el('span', 'row-hint', locked ? L('Şifresiz gelene verilemez; yalnızca şifreyle girenlere verilir.') : hint));
    if (locked) {
      c.checked = false;
      c.disabled = true;
      l.dataset.tip = L('Kilit ekranı ve gizlenen programlar şifresiz gelene verilemez. Yalnızca şifreyle girenlere verilir.');
      c.dataset.tipAt = '';
      l.dataset.tipTouch = '';
    }
    l.append(tx, c);
    box.append(l);
  }
}
function readPerms(box) {
  const p = {};
  for (const [k] of PERMS) p[k] = false;
  for (const c of box.querySelectorAll('input[data-key]')) p[c.dataset.key] = c.checked;
  return p;
}
const NEW_PERMS = { control: true, clipboard: true, files: true };


// askConfirm: geri alınamayan işlemler için onay penceresi.
let askYes = null;
function askConfirm(title, text, yesLabel, onYes) {
  $('askTitle').textContent = title;
  $('askText').textContent = text;
  $('askYes').textContent = yesLabel;
  askYes = onYes;
  $('askModal').classList.remove('hidden');
  $('askNo').focus();
}
function closeAsk() { askYes = null; $('askModal').classList.add('hidden'); }
$('askNo').onclick = closeAsk;
$('askYes').onclick = () => { const f = askYes; closeAsk(); if (f) f(); };
$('askModal').onclick = (e) => { if (e.target === $('askModal')) closeAsk(); };
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && askYes) closeAsk(); });

let accTarget = null;
function openAccess(t) {
  const s = state || {};
  let perms, title, lead;
  if (t.how === 'new') {
    perms = NEW_PERMS; title = L('Sabit şifre ekle'); lead = L('Bu şifreyi bilen kişi onay beklemeden bağlanır. Ne yapabileceğini aşağıdan seç.');
    $('accName').value = ''; $('accPw').value = '';
  } else if (t.how === 'fixed') {
    const fp = (s.passwords || []).find((x) => x.id === t.pass);
    if (!fp) return;
    perms = fp.perms; title = L("“{0}” şifresi", fp.name); lead = L('Bu şifreyle girenlerin yapabilecekleri. Adını ve şifresini de buradan değiştirirsin.');
    $('accName').value = fp.name; $('accPw').value = '';
  } else if (t.how === 'password') {
    perms = (s.access || {}).password; title = L('Değişken şifre'); lead = L('Bağlan sayfasında yazan, değişen şifreyle girenlerin yapabilecekleri.');
  } else {
    perms = (s.access || {}).request; title = L('Şifresiz bağlananlar'); lead = L('Senin onayınla gelenlerin ve toplantıya katılanların yapabilecekleri.');
  }
  accTarget = t;
  $('accTitle').textContent = title;
  $('accLead').textContent = lead;
  const pwField = t.how === 'fixed' || t.how === 'new';
  $('accFields').classList.toggle('hidden', !pwField);
  $('accPw').placeholder = t.how === 'new' ? L('Şifre (en az 8 karakter)') : L('Yeni şifre (boş bırakırsan değişmez)');
  $('accSave').textContent = t.how === 'new' ? L('Ekle') : L('Kaydet');
  permChecks($('accPerms'), perms, t.how === 'new' ? 'fixed' : t.how, 'rows');
  $('accModal').classList.remove('hidden');
  (t.how === 'new' ? $('accPw') : t.how === 'fixed' ? $('accName') : $('accSave')).focus();
}
function closeAccess() { accTarget = null; $('accModal').classList.add('hidden'); }
$('editPassword').onclick = () => openAccess({ how: 'password' });
$('editRequest').onclick = () => openAccess({ how: 'request' });
$('accCancel').onclick = closeAccess;
$('accModal').onclick = (e) => { if (e.target === $('accModal')) closeAccess(); };
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && accTarget) closeAccess(); });
$('accForm').onsubmit = async (e) => {
  e.preventDefault();
  const t = accTarget;
  if (!t) return;
  const perms = readPerms($('accPerms'));
  const pw = $('accPw').value;
  if ((t.how === 'fixed' && pw || t.how === 'new') && pw.length < 8) { toast(L('Sabit şifre en az 8 karakter olmalı')); $('accPw').focus(); return; }
  $('accSave').disabled = true;
  try {
    if (t.how === 'new') await api('passwords', { op: 'add', name: $('accName').value, password: pw, perms });
    else if (t.how === 'fixed') await api('passwords', { op: 'edit', id: t.pass, name: $('accName').value, password: pw, perms });
    else await api('access', { how: t.how, pass: '', perms });
    toast(t.how === 'new' ? L('Sabit şifre eklendi') : pw ? L('Kaydedildi, şifre değişti') : L('Kaydedildi'));
    closeAccess();
  } catch (err) { toast(err.message); }
  $('accSave').disabled = false;
};
$('passAddBtn').onclick = $('passAddBtn2').onclick = () => openAccess({ how: 'new' });

$('padDriver').onclick = () => api('pad/driver', {}).catch((err) => toast(err.message));
$('padFolder').onclick = () => api('pad/folder', {}).catch((err) => toast(err.message));

function renderPad(p) {
  p = p || {};
  $('padDriver').classList.toggle('hidden', !p.supported || !!p.driver);
  $('padDot').className = 'dot ' + (!p.supported ? 'off' : p.driver ? 'ok' : 'err');
  $('padState').textContent = !p.supported ? L('Desteklenmiyor') : p.driver ? L('Kurulu') : L('Kurulu değil');
  $('padHint').textContent = !p.supported
    ? L("Sanal oyun kolu şimdilik yalnızca Windows'ta var. Oyun modunun görüntü ayarları burada da çalışır.")
    : p.driver
      ? L('Kurulu; ek bir şey yapmana gerek yok.')
      : L('Oyun kolu için bu bilgisayara ViGEmBus sürücüsü kurulmalı (ücretsiz, bir kez). Kurduktan sonra uygulamayı yeniden başlatman gerekmez.');
  $('padDll').classList.toggle('hidden', !p.supported);
  $('padDllPath').textContent = p.dllPath || '—';
  $('padDllSha').textContent = p.dllSha ? 'SHA-256: ' + p.dllSha : '';
}

function renderPads(list) {
  list = list || [];
  const ul = $('padList');
  ul.textContent = '';
  list.forEach((u, i) => {
    const li = document.createElement('li');
    const dot = document.createElement('span');
    dot.className = L('dot ok');
    const name = document.createElement('span');
    name.textContent = u.name || L('Bağlanan kişi');
    const no = document.createElement('span');
    no.className = 'pad-no';
    no.textContent = L('Kol ') + (i + 1);
    li.append(dot, name, no);
    ul.appendChild(li);
  });
  $('padEmpty').classList.toggle('hidden', list.length > 0);
  $('navPadCount').textContent = list.length;
  $('navPadCount').classList.toggle('hidden', !list.length);
}

$('maxViewers').onchange = (e) => api('settings', { maxViewers: +e.target.value }).catch((err) => toast(err.message));
$('langSel').onchange = (e) => api('settings', { lang: e.target.value }).catch((err) => toast(err.message));
$('closeMode').onchange = (e) => api('settings', { quitOnClose: e.target.value === 'quit' }).catch((err) => toast(err.message));

function renderSettings(s) {
  renderPad(s.pad);
  renderPads(s.pads);
  if (document.activeElement !== $('maxViewers')) $('maxViewers').value = String(s.maxViewers || 10);
  $('closeRow').classList.toggle('hidden', !s.tray);
  if (/Mac/.test(navigator.platform)) $('autoStartHint').textContent = L('Arka planda, menü çubuğundaki simgede başlar.');
  if (document.activeElement !== $('closeMode')) $('closeMode').value = s.quitOnClose ? 'quit' : 'bg';
  if (document.activeElement !== $('langSel')) $('langSel').value = s.langSetting || '';
  for (const k of SWITCHES) {
    if (document.activeElement !== $(k)) $(k).checked = !!s[k];
  }
  $('onlineHint').textContent = s.online
    ? (s.hub ? L('ID ile bağlanılabilir.') : L('Tünel açık; geçici adresle bağlanılabilir.'))
    : L('Kapalıyken kimse bu bilgisayara bağlanamaz.');

  const id = s.deviceId || '';
  $('setId').textContent = id ? (/^\d{9}$/.test(id) ? fmtId(id) : id) : '—';
  $('setIdHint').textContent = s.server
    ? (id ? L('Kalıcıdır; uygulama kapanıp açılınca değişmez.') : L('Sunucuya bağlanınca görünür.'))
    : L('Sunucusuz modda kalıcı ID yok; tünel her açılışta yeni adres alır.');
  $('renameForm').classList.toggle('hidden', !s.server || !id);

  const link = s.server && id ? s.server + '/c/' + id : '';
  $('browserLink').textContent = link;
  // Bağlan sayfası: tarayıcı adresi (tarayıcıdan erişim açıksa); bağlantılar kapalıyken kart
  // yalnızca anahtardan ibaret.
  $('homeLink').textContent = link;
  $('homeLinkBox').classList.toggle('hidden', !s.allowBrowser || !link);
  $('thisPc').classList.toggle('pc-off', !s.online);
  $('thisPcLead').textContent = s.online
    ? (s.tempPass === false
      ? (s.passwordOnly ? L('Değişken şifre kapalı; yalnızca sabit şifreyle bağlanılır.') : L('Değişken şifre kapalı; ID\'ni verdiğin kişi bağlantı isteği gönderir, sen onaylarsın.'))
      : s.passwordOnly ? L('Bağlanacak kişiye ID\'ni ve şifreni ver; şifresiz istek kabul edilmez.') : L('Şifreyi de verirsen onay beklemeden bağlanır.'))
    : L('Gelen bağlantılar kapalı. Açınca ID ve şifre burada görünür.');
  $('browserLinkRow').classList.toggle('hidden', !s.allowBrowser || !link);
  $('browserHint').textContent = s.allowBrowser
    ? (link ? L('Aşağıdaki adresi açan kişi şifreyle bağlanabilir.') : L('Tünel adresini tarayıcıda açan kişi şifreyle bağlanabilir.'))
    : L('Uygulaması olmayan biri tarayıcıdan şifreyle bağlanabilir.');

  renderWake(s);

  $('adminSection').classList.toggle('hidden', !s.elevated && !s.canElevate);
  $('adminState').textContent = s.elevated ? L('Yönetici olarak çalışıyor') : L('Normal kullanıcı olarak çalışıyor');
  $('elevate').classList.toggle('hidden', !s.canElevate);

  $('appVersion').textContent = s.version || '';
  $('sideVer').textContent = s.version || '';
  const u = s.update;
  // Güncelle düğmesi: sol alttaki sürüm satırı, Ayarlar > Hakkında ve (dar ekranda) üstteki şerit.
  const canInstall = !!u && (u.status === 'available' && !u.msg || u.status === 'error');
  for (const id of ['updInstall2', 'sideUpd']) {
    $(id).classList.toggle('hidden', !canInstall);
    $(id).textContent = u && u.status === 'error' ? L('Tekrar dene') : u ? L("Güncelle ({0})", u.version) : L('Güncelle');
  }
  $('sideUpdState').textContent = !u ? ({ checking: L('Denetleniyor…'), ok: L('Güncel'), error: L('Denetlenemedi') }[s.updCheck] || '')
    : u.status === 'available' ? L('Yeni sürüm var')
      : u.status === 'downloading' ? L('İndiriliyor…') : u.status === 'installing' ? L('Kuruluyor…') : u.status === 'error' ? L('Güncellenemedi') : '';
  $('sideUpdState').className = 'side-ver-state' + (u && u.status === 'available' ? ' new' : u && u.status === 'error' ? ' bad' : '');
  $('updateBar').classList.toggle('hidden', !u);
  $('updateBar').classList.toggle('avail', !!u && u.status === 'available'); // geniş ekranda sol alttaki düğme yeter
  if (u && u.status === 'available' && u.url) { $('sideUpdState').href = u.url; $('sideUpdState').title = L('Neler yeni?'); } else $('sideUpdState').removeAttribute('href');
  $('navUpd').classList.toggle('hidden', !u || u.status !== 'available');
  $('tabUpd').classList.toggle('hidden', !u || u.status !== 'available');
  if (u) {
    $('updText').textContent = u.status === 'available'
      ? L("Yeni sürüm var: {0}", u.version) + (u.msg ? ' · ' + u.msg : '')
      : `${u.version}: ${u.msg}`;
    $('updNotes').href = u.url || '#';
    $('updInstall').classList.toggle('hidden', u.status === 'downloading' || u.status === 'installing' || !!u.msg && u.status === 'available');
    $('updInstall').textContent = u.status === 'error' ? L('Tekrar dene') : L('Güncelle');
    $('updState').textContent = u.status === 'available' ? L("Yeni sürüm var: {0}", u.version) : u.msg;
  }
}

// ---- sayfalar ----
// Sol menü (dar ekranda alttaki sekme çubuğu) sayfalar arasında geçer; adres çubuğundaki
// #home / #devices / #meeting / #settings ile hatırlanır. Panel modunda (sağ alttaki küçük
// oturum penceresi) yalnızca Toplantı sayfası gösterilir.
const panelMode = new URLSearchParams(location.search).get('panel') === '1';
const PAGES = ['home', 'devices', 'meeting', 'game', 'settings'];
let currentPage = '';
function showPage(name) {
  if (panelMode) name = 'meeting';
  if (!PAGES.includes(name)) name = 'home';
  currentPage = name;
  for (const p of PAGES) $('page-' + p).classList.toggle('hidden', p !== name);
  for (const a of document.querySelectorAll('.nav')) a.classList.toggle('on', a.dataset.page === name);
  if (name === 'meeting' && !panelMode) chatSeen = (state && state.chat || []).length;
  document.querySelector('.content').scrollTop = 0;
}
window.addEventListener('hashchange', () => showPage(location.hash.slice(1)));
// Panel sekmeleri: Kişiler / Sohbet / Araçlar (sayfa kaymaz, her sekme kendi içinde kayar).
let panelTab = 'people';
function setPanelTab(t) {
  panelTab = t;
  document.body.dataset.tab = t;
  for (const b of document.querySelectorAll('.ptabs [data-tab]')) b.classList.toggle('on', b.dataset.tab === t);
  if (t === 'chat') {
    chatSeen = (state && state.chat || []).length;
    $('ptChat').classList.add('hidden');
    $('chatList').scrollTop = $('chatList').scrollHeight;
    setTimeout(() => $('chatInput').focus(), 0);
  }
}
for (const b of document.querySelectorAll('.ptabs [data-tab]')) b.onclick = () => setPanelTab(b.dataset.tab);
if (panelMode) {
  document.body.classList.add('panel');
  setPanelTab('people');
  document.title = L('Meetdesk · Oturum');
  $('openMain').classList.remove('hidden');
  $('openMain').onclick = () => api('ui/main').catch(() => {});
}
showPage(location.hash.slice(1) || 'home');
$('teamCreateBtn').onclick = () => { teamForm = teamForm === 'create' ? '' : 'create'; renderPeers(); };
$('teamJoinBtn').onclick = () => { teamForm = teamForm === 'join' ? '' : 'join'; renderPeers(); };

$('renameForm').onsubmit = async (e) => {
  e.preventDefault();
  const v = $('renameInput').value.trim();
  if (!v) return;
  try {
    await api('settings/rename', { id: v });
    $('renameInput').value = '';
    toast(L('ID değişti'));
  } catch (err) { toast(err.message); }
};
$('renameRandom').onclick = async () => {
  try {
    await api('settings/rename', { id: '' });
    toast(L('Yeni ID alındı'));
  } catch (err) { toast(err.message); }
};
$('browserCopy').onclick = () => copy($('browserLink').textContent, L('Adres'));
$('homeLinkCopy').onclick = () => copy($('homeLink').textContent, L('Adres'));
// Paylaş: WhatsApp / Telegram / e-posta (uygulama açar) ya da varsa Windows'un paylaş penceresi.
const shareText = () => L("Bu bilgisayara tarayıcıdan bağlanmak için: {0}", $('homeLink').textContent);
function setShareMenu(open) {
  $('shareMenu').classList.toggle('hidden', !open);
  $('homeShare').setAttribute('aria-expanded', open);
}
if (navigator.share) $('shareNative').classList.remove('hidden');
$('homeShare').onclick = (e) => { e.stopPropagation(); setShareMenu($('shareMenu').classList.contains('hidden')); };
for (const b of document.querySelectorAll('#shareMenu [data-to]')) {
  b.onclick = async () => {
    setShareMenu(false);
    const link = $('homeLink').textContent;
    if (b.dataset.to === 'native') {
      try { await navigator.share({ title: L('Meetdesk'), text: L('Bu bilgisayara tarayıcıdan bağlanmak için:'), url: link }); } catch {}
      return;
    }
    api('share', { to: b.dataset.to, text: b.dataset.to === 'telegram' ? link : shareText() }).catch((err) => toast(err.message));
  };
}
document.addEventListener('click', (e) => { if (!e.target.closest('.share-wrap')) setShareMenu(false); });
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') setShareMenu(false); });

$('elevate').onclick = async () => {
  try {
    await api('elevate');
    toast(L('Yönetici olarak yeniden başlatılıyor…'));
  } catch (err) { toast(err.message); }
};

async function checkUpdates() {
  $('updCheck').disabled = true;
  $('sideCheck').disabled = true;
  $('sideCheck').classList.add('spin');
  $('sideUpdState').textContent = L('Denetleniyor…');
  try {
    const r = await fetch('/api/update/check', { method: 'POST' });
    if (!r.ok) throw new Error((await r.text()).trim());
    const j = await r.json();
    if (!j.update) { $('updState').textContent = L('Güncel: en son sürümü kullanıyorsun.'); toast(L('Güncel: en son sürümü kullanıyorsun')); }
    else toast(L("Yeni sürüm var: {0}", (state && state.update && state.update.version) || '').trim());
  } catch (err) { toast(err.message || L('Denetlenemedi')); }
  $('updCheck').disabled = false;
  $('sideCheck').disabled = false;
  $('sideCheck').classList.remove('spin');
  if (state) render(state);
}
$('updCheck').onclick = checkUpdates;
$('sideCheck').onclick = checkUpdates;
const installUpdate = () => api('update/install').catch((err) => toast(err.message));
$('updInstall').onclick = installUpdate;
$('updInstall2').onclick = installUpdate;
$('sideUpd').onclick = installUpdate;

// Ad: bir kez girilir, sonraki açılışlarda hatırlanır. Boşsa işletim sistemindeki ad.
(function initName() {
  let saved = '';
  try { saved = localStorage.getItem('name') || ''; } catch {}
  if (saved) {
    $('myName').value = saved;
  } else {
    fetch('/api/me').then((r) => r.json()).then((j) => { if (!$('myName').value) $('myName').value = j.name || ''; showName(false); }).catch(() => {});
  }
  // Ad belliyse alan yerine tek satır yazı; Değiştir'e basınca alan açılır.
  function showName(edit) {
    const n = $('myName').value.trim();
    $('asNameText').textContent = n;
    $('asName').classList.toggle('hidden', edit || !n);
    $('nameField').classList.toggle('hidden', !edit && !!n);
  }
  $('myName').onchange = () => { try { localStorage.setItem('name', $('myName').value.trim()); } catch {} };
  $('myName').onblur = () => showName(false);
  $('asNameEdit').onclick = () => { showName(true); $('myName').focus(); $('myName').select(); };
  showName(false);
})();
$('accept').onclick = () => state && state.pending && api('host/confirm', { id: state.pending.id, accept: true }).catch((e) => toast(e.message));
$('reject').onclick = () => state && state.pending && api('host/confirm', { id: state.pending.id, accept: false }).catch((e) => toast(e.message));
$('quit').onclick = async () => {
  await api('quit').catch(() => {});
  window.close();
};

// ---- uzak bilgisayar ----

function normalizeId(raw) {
  let id = raw.trim().replace(/\s+/g, '');
  const m = id.match(/^(?:https?:\/\/)?([a-z0-9-]+)\.trycloudflare\.com\/?$/i);
  if (m) id = m[1];
  return id.toLowerCase();
}

// Açık bağlantı pencereleri: id -> pencere. Aynı cihaza ikinci kez tıklanınca o pencereye geçilir.
const openWins = new Map();
function openWin(id) {
  const w = openWins.get(id);
  if (w && !w.closed) return w;
  openWins.delete(id);
  return null;
}

async function startConnection(id, pw) {
  const label = /^\d{9}$/.test(id) ? fmtId(id) : id;
  const conn = { id, pw, name: $('myName').value.trim(), label };
  // Uygulamanın kendi penceresi (çerçevesiz WebView2 / WKWebView). Yoksa tarayıcı penceresi.
  try {
    const r = await fetch('/api/viewer/open', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(conn),
    });
    if (r.ok) {
      setTimeout(loadPeers, 1500);
      return;
    }
  } catch {}
  pendingConnections.push(conn);
  const w = window.open('view.html', 'rd_' + id.replace(/[^a-z0-9]/gi, '_'), 'popup=yes,width=1280,height=800');
  if (!w) {
    pendingConnections.pop();
    $('connectErr').textContent = L('Pencere açılamadı.');
    return;
  }
  openWins.set(id, w);
  setTimeout(loadPeers, 3000);
}

$('connectForm').onsubmit = (e) => {
  e.preventDefault();
  $('connectErr').textContent = '';
  const id = normalizeId($('remoteId').value);
  const pw = $('remotePw').value;
  if (!id) return;
  if (state && (id === state.id || id === state.deviceId)) {
    $('connectErr').textContent = L('Bu, bu bilgisayarın kendi ID\'si.');
    return;
  }
  const w = openWin(id);
  if (w) { w.focus(); return; }
  startConnection(id, pw);
  $('remotePw').value = '';
  syncConnectLabel();
};

// ---- kayıtlı cihazlar, gruplar ve takımlar ----

let peers = [];
let teams = [];
let editing = null;   // adı düzenlenen cihazın ID'si
let grouping = null;  // grubu düzenlenen cihazın ID'si
let teamForm = '';    // '' | 'create' | 'join'
let openTeam = null;  // ayrıntısı (davet kodu, ayarlar) açık takım
const collapsed = new Set(JSON.parse(localStorageGet('rd_collapsed') || '[]'));

function localStorageGet(k) { try { return localStorage.getItem(k); } catch { return null; } }
function localStorageSet(k, v) { try { localStorage.setItem(k, v); } catch {} }

async function loadPeers() {
  try {
    const [r1, r2] = await Promise.all([fetch('/api/peers'), fetch('/api/teams')]);
    if (r1.ok) peers = await r1.json();
    if (r2.ok) teams = await r2.json();
    checkWaking();
    if (!editing && !grouping && !(document.activeElement && document.activeElement.closest('#peers form'))) renderPeers();
  } catch {}
}

function savePeer(body) {
  return api('peers', body).then(loadPeers).catch((e) => toast(e.message));
}

function teamOp(body) {
  return api('teams', body).then(() => setTimeout(loadPeers, 300)).catch((e) => { toast(e.message); throw e; });
}

function iconBtn(text, title, onclick) {
  const b = document.createElement('button');
  b.type = 'button';
  b.className = 'icon';
  b.textContent = text;
  b.title = title;
  b.onclick = (e) => { e.stopPropagation(); onclick(); };
  return b;
}

function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}

// connectMany: listedeki çevrimiçi cihazların hepsine ayrı pencerelerde bağlanır
// (şifre yok: her biri bağlantı isteği olarak gider).
function connectMany(ids) {
  const list = ids.filter((id) => !openWin(id));
  if (!list.length) { toast(L('Bağlanılacak çevrimiçi cihaz yok')); return; }
  list.forEach((id, i) => setTimeout(() => startConnection(id, ''), i * 400));
  toast(L("{0} cihaza bağlantı isteği gönderiliyor", list.length));
}

function sectionHead(key, title, count, actions) {
  const h = el('div', 'group-head');
  const t = el('button', 'group-toggle');
  t.type = 'button';
  t.setAttribute('aria-expanded', String(!collapsed.has(key)));
  t.append(el('span', 'chev', collapsed.has(key) ? '▸' : '▾'), el('span', 'group-title', title));
  if (count) t.append(el('span', 'group-count', count));
  t.onclick = () => {
    if (collapsed.has(key)) collapsed.delete(key); else collapsed.add(key);
    localStorageSet('rd_collapsed', JSON.stringify([...collapsed]));
    renderPeers();
  };
  h.appendChild(t);
  const acts = el('div', 'group-acts');
  for (const a of actions || []) if (a) acts.appendChild(a);
  h.appendChild(acts);
  return h;
}

function smallBtn(text, title, onclick, cls) {
  const b = el('button', 'small ' + (cls || ''), text);
  b.type = 'button';
  b.title = title || '';
  b.onclick = (e) => { e.stopPropagation(); onclick(); };
  return b;
}

// deviceRow: tek cihaz satırı (kayıtlı cihaz ya da takım üyesi).
function deviceRow(d, opts) {
  const row = el('div', 'peer');
  row.tabIndex = 0;
  const connectedWin = d.open || openWin(d.id);
  const dot = el('span', 'dot ' + (d.online ? 'ok' : 'off'));
  dot.title = d.online ? L('Çevrimiçi') : L('Çevrimdışı');
  row.appendChild(dot);

  const text = el('div', 'peer-text');
  const inlineInput = (value, placeholder, save, listId) => {
    const inp = document.createElement('input');
    inp.type = 'text';
    inp.maxLength = 40;
    inp.value = value || '';
    inp.placeholder = placeholder;
    if (listId) inp.setAttribute('list', listId);
    inp.onclick = (e) => e.stopPropagation();
    let finished = false;
    const done = (ok) => {
      if (finished) return;
      finished = true;
      editing = grouping = null;
      if (ok) save(inp.value); else renderPeers();
    };
    inp.onkeydown = (e) => {
      e.stopPropagation();
      if (e.key === 'Enter') done(true);
      if (e.key === 'Escape') done(false);
    };
    inp.onblur = () => done(true);
    setTimeout(() => inp.focus(), 0);
    return inp;
  };
  if (!opts.team && editing === d.id) {
    text.appendChild(inlineInput(d.name, L('Cihaz adı'), (v) => savePeer({ id: d.id, name: v })));
  } else if (!opts.team && grouping === d.id) {
    text.appendChild(inlineInput(d.group, L('Grup adı (boş: gruptan çıkar)'), (v) => savePeer({ id: d.id, group: v }), 'groupNames'));
  } else {
    const title = opts.team ? (d.name || d.label || fmtId(d.id)) : (d.name || fmtId(d.id));
    const name = el('div', 'peer-name', title);
    if (d.self) name.appendChild(el('span', 'tag', L('bu bilgisayar')));
    if (d.owner) name.appendChild(el('span', 'tag', 'sahip'));
    const sub = el('div', 'peer-sub', (title !== fmtId(d.id) ? fmtId(d.id) + ' · ' : '') +
      (d.self ? 'sen' : waking.has(d.id) ? L('uyandırılıyor…') : connectedWin ? L('bağlısın') : d.online ? L('çevrimiçi') : L('çevrimdışı')));
    text.append(name, sub);
  }
  row.appendChild(text);

  const acts = el('div', 'peer-acts');
  if (d.canWake && !d.online && !connectedWin && !waking.has(d.id)) {
    const b = el('button', 'small wake', L('Uyandır'));
    b.type = 'button';
    b.onclick = (e) => { e.stopPropagation(); wakePeer(d.id, d.name || fmtId(d.id)); };
    acts.append(b);
  }
  if (opts.compact) {
    // Son bağlantılar: düzenleme yok
  } else if (opts.team) {
    if (opts.canKick && !d.self) {
      acts.append(iconBtn('✕', L('Takımdan çıkar'), () => {
        if (confirmInline(row, L("{0} takımdan çıkarılsın mı?", d.label || fmtId(d.id)), () => teamOp({ op: 'kick', tid: opts.tid, id: d.id }))) return;
      }));
    }
  } else {
    const star = iconBtn(d.fav ? '★' : '☆', d.fav ? L('Favorilerden çıkar') : L('Favorilere ekle'),
      () => savePeer({ id: d.id, fav: !d.fav }));
    if (d.fav) star.classList.add('on');
    acts.append(
      star,
      iconBtn('▤', L('Gruba ekle / grubunu değiştir'), () => { grouping = d.id; renderPeers(); }),
      iconBtn('✎', L('Ad ver'), () => { editing = d.id; renderPeers(); }),
      iconBtn('✕', L('Listeden kaldır'), () => savePeer({ id: d.id, delete: true })),
    );
  }
  row.appendChild(acts);

  const pick = () => {
    if (d.self) return;
    if (d.open) { startConnection(d.id, ''); return; } // açık pencereyi öne getirir
    const w = openWin(d.id);
    if (w) { w.focus(); return; }
    $('remoteId').value = fmtId(d.id);
    $('remotePw').value = '';
    $('remotePw').focus();
    syncConnectLabel();
    if (!d.online) toast(L('Bu cihaz şu an çevrimdışı görünüyor'));
  };
  row.onclick = pick;
  row.onkeydown = (e) => { if (e.key === 'Enter' && e.target === row) pick(); };
  return row;
}

// confirmInline: satırın altında küçük bir "emin misin" kutusu (tarayıcı confirm() yerine).
function confirmInline(after, text, onYes) {
  const old = document.querySelector('.confirm-inline');
  if (old) old.remove();
  const box = el('div', 'confirm-inline');
  box.append(el('span', '', text));
  const yes = smallBtn(L('Evet'), '', () => { box.remove(); onYes(); }, 'danger');
  const no = smallBtn(L('Vazgeç'), '', () => box.remove());
  box.append(yes, no);
  after.after(box);
  return true;
}

function teamForms(box) {
  if (!teamForm) return;
  const f = document.createElement('form');
  f.className = 'team-form';
  const inp = document.createElement('input');
  inp.type = 'text';
  inp.maxLength = teamForm === 'join' ? 12 : 40;
  inp.placeholder = teamForm === 'join' ? L('Davet kodu (ör. K7M2QX9PRT)') : L('Takım adı (ör. Ofis, Aile)');
  inp.spellcheck = false;
  if (teamForm === 'join') inp.style.textTransform = 'uppercase';
  const ok = el('button', 'primary small', teamForm === 'join' ? L('Katıl') : L('Oluştur'));
  ok.type = 'submit';
  const cancel = smallBtn(L('Vazgeç'), '', () => { teamForm = ''; renderPeers(); });
  f.append(inp, ok, cancel);
  f.onsubmit = async (e) => {
    e.preventDefault();
    const v = inp.value.trim();
    if (!v) return;
    ok.disabled = true;
    try {
      if (teamForm === 'join') await teamOp({ op: 'join', code: v });
      else await teamOp({ op: 'create', name: v });
      toast(teamForm === 'join' ? L('Takıma katıldın') : L('Takım oluşturuldu'));
      teamForm = '';
      renderPeers();
    } catch {
      ok.disabled = false;
    }
  };
  box.appendChild(f);
  setTimeout(() => inp.focus(), 0);
}

function renderTeam(box, t) {
  const online = t.members.filter((m) => m.online && !m.self);
  const key = 'team:' + t.tid;
  const detail = openTeam === t.tid;
  box.appendChild(sectionHead(key, t.name, L("{0}/{1} çevrimiçi", online.length + 1, t.members.length), [
    online.length > 1 ? smallBtn(L('Hepsine bağlan'), L('Takımdaki çevrimiçi cihazların hepsine ayrı pencerelerde bağlan'), () => connectMany(online.map((m) => m.id))) : null,
    smallBtn(detail ? L('Kapat') : L('Davet et'), L('Davet kodu ve takım ayarları'), () => { openTeam = detail ? null : t.tid; renderPeers(); }),
  ]));
  if (collapsed.has(key)) return;
  if (detail) {
    const d = el('div', 'team-detail');
    const row = el('div', 'team-code');
    row.append(el('span', 'muted', L('Davet kodu')), el('b', 'mono', t.code));
    row.append(smallBtn(L('Kopyala'), '', () => copy(t.code, L('Davet kodu'))));
    d.appendChild(row);
    d.appendChild(el('p', 'hint', L('Bu kodu takıma katılacak bilgisayarda Cihazlar > Koda katıl alanına girin. Takımdakiler birbirinin cihazlarını ve çevrimiçi durumunu görür; bağlanmak için yine şifre ya da onay gerekir.')));
    const acts = el('div', 'team-acts');
    if (t.owner) {
      acts.append(smallBtn(L('Kodu yenile'), L('Eski kod geçersiz olur'), () => teamOp({ op: 'code', tid: t.tid }).then(() => toast(L('Yeni davet kodu oluşturuldu')), () => {})));
      const del = smallBtn(L('Takımı sil'), '', () => confirmInline(del, L("\"{0}\" herkes için silinsin mi?", t.name), () => teamOp({ op: 'delete', tid: t.tid }).then(() => { openTeam = null; }, () => {})), 'danger');
      acts.append(del);
    }
    const leave = smallBtn(L('Takımdan ayrıl'), '', () => confirmInline(leave, L("\"{0}\" takımından ayrılınsın mı?", t.name), () => teamOp({ op: 'leave', tid: t.tid }).then(() => { openTeam = null; }, () => {})), 'danger');
    acts.append(leave);
    d.appendChild(acts);
    box.appendChild(d);
  }
  for (const m of t.members) box.appendChild(deviceRow(m, { team: true, tid: t.tid, canKick: t.owner }));
}

function renderRecent() {
  const list = peers.slice().sort((a, b) => (b.last || 0) - (a.last || 0)).filter((p) => p.last).slice(0, 4);
  $('recentBox').classList.toggle('hidden', !list.length || !(state && state.hub));
  const box = $('recentList');
  box.innerHTML = '';
  for (const p of list) box.appendChild(deviceRow(p, { compact: true }));
}

function renderPeers() {
  renderRecent();
  const box = $('peers');
  box.innerHTML = '';
  const hub = !state || !!state.hub;
  $('teamActs').classList.toggle('hidden', !hub);
  // Sunucusuz modda kalıcı ID yok: kayıtlı cihaz listesi ve takımlar gösterilmez.
  const empty = !hub || (!peers.length && !teams.length && !teamForm);
  $('devicesEmpty').classList.toggle('hidden', !empty);
  $('devicesEmptyText').textContent = hub
    ? L('Bir bilgisayara bağlandığında burada listelenir. Takım kurarak ekibinin bilgisayarlarını tek listede toplayabilirsin.')
    : L('Cihaz listesi ve takımlar buluşma sunucusuyla çalışır; bu sürüm sunucusuz modda.');
  box.classList.toggle('hidden', empty);
  if (!hub) return;

  teamForms(box);
  if (teams.length) {
    const head = el('div', 'list-head', L('Takımlar'));
    box.appendChild(head);
  }
  for (const t of teams) renderTeam(box, t);

  // Kendi cihaz listem: gruplara göre
  if (!peers.length) return;
  box.appendChild(el('div', 'list-head', L('Cihazlarım')));
  const groups = new Map();
  for (const p of peers) {
    const g = p.group || '';
    if (!groups.has(g)) groups.set(g, []);
    groups.get(g).push(p);
  }
  const names = [...groups.keys()].filter(Boolean).sort((x, y) => x.localeCompare(y, 'tr'));
  // Grup adı önerileri
  const dl = document.createElement('datalist');
  dl.id = 'groupNames';
  for (const n of names) { const o = document.createElement('option'); o.value = n; dl.appendChild(o); }
  box.appendChild(dl);
  const order = names.length ? [...names, ''] : [''];
  for (const g of order) {
    const list = groups.get(g);
    if (!list) continue;
    if (names.length) {
      const key = 'grp:' + g;
      const on = list.filter((p) => p.online);
      box.appendChild(sectionHead(key, g || L('Grupsuz'), `${on.length}/${list.length}`, [
        on.length > 1 ? smallBtn(L('Hepsine bağlan'), L('Bu gruptaki çevrimiçi cihazların hepsine bağlan'), () => connectMany(on.map((p) => p.id))) : null,
      ]));
      if (collapsed.has(key)) continue;
    }
    for (const p of list) box.appendChild(deviceRow(p, {}));
  }
}

loadPeers();
setInterval(loadPeers, 5000);
connectEvents();

// ---- sesli görüşme (toplantı) ----
// Bu bilgisayar her bağlı kişiyle ayrı bir ses bağlantısı kurar ve her birine
// "mikrofonum + diğer herkesin sesi" karışımını gönderir: herkes herkesi duyar.

class Conference {
  constructor() {
    this.on = false;
    this.calls = new Map(); // sid -> {call, dest, src}
    this.ctx = null;
    this.mic = null;
    this.micGain = null;
    this.muted = false;
    this.incoming = null; // görüşme kapalıyken gelen ilk arama (sid)
    this.known = new Set(); // görülmüş oturumlar: yalnızca sonradan katılan aranır
  }

  key() {
    return [...this.calls].map(([sid, c]) => sid + c.call.state).join(',') + (this.on ? '+' : '-');
  }
  stateOf(sid) {
    const c = this.calls.get(sid);
    if (!c || c.call.state === 'idle' || c.call.state === 'error') return '';
    return c.call.state === 'active' ? 'active' : c.call.state === 'incoming' ? 'incoming' : 'connecting';
  }

  async ensureAudio() {
    if (this.ctx) return;
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) throw new Error('Bu pencerede mikrofon kullanılamıyor.');
    let mic;
    try {
      mic = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true }, video: false });
    } catch (e) {
      throw new Error(e && e.name === 'NotAllowedError' ? L('Mikrofon izni verilmedi.') : L('Mikrofon açılamadı.'));
    }
    this.ctx = new AudioContext();
    this.mic = mic;
    this.micGain = this.ctx.createGain();
    const micSrc = this.ctx.createMediaStreamSource(mic);
    micSrc.connect(this.micGain);
    this.meters = new Map(); // sid (0: ben) -> {an, buf, until}
    this.addMeter(0, micSrc);
    this.speaking = '';
    this.meterTimer = setInterval(() => this.measure(), 120);
  }

  // Konuşan göstergesi: her sesin seviyesi ölçülür; eşiği geçen kısa bir süre "konuşuyor" sayılır.
  addMeter(sid, src) {
    const an = this.ctx.createAnalyser();
    an.fftSize = 512;
    src.connect(an);
    this.meters.set(sid, { an, buf: new Float32Array(an.fftSize), until: 0 });
  }
  measure() {
    if (!this.ctx) return;
    const now = performance.now();
    const ids = [];
    for (const [sid, m] of this.meters) {
      if (sid === 0 && this.muted) continue;
      m.an.getFloatTimeDomainData(m.buf);
      let sum = 0;
      for (const v of m.buf) sum += v * v;
      if (Math.sqrt(sum / m.buf.length) > 0.025) m.until = now + 450;
      if (m.until > now) ids.push(sid);
    }
    const key = ids.join(',');
    if (key === this.speaking) return;
    this.speaking = key;
    fetch('/api/speaking', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ids }) }).catch(() => {});
  }

  // streamFor: sid'ye gönderilecek karışım (mikrofon + o kişi hariç herkes).
  streamFor(sid) {
    const dest = this.ctx.createMediaStreamDestination();
    this.micGain.connect(dest);
    for (const [other, c] of this.calls) if (other !== sid && c.src) c.src.connect(dest);
    this.calls.get(sid).dest = dest;
    return dest.stream;
  }

  addRemote(sid, stream) {
    const me = this.calls.get(sid);
    if (!me || !this.ctx) return;
    if (me.src) try { me.src.disconnect(); } catch {}
    me.src = this.ctx.createMediaStreamSource(stream);
    for (const [other, c] of this.calls) if (other !== sid && c.dest) me.src.connect(c.dest);
    this.addMeter(sid, me.src);
  }

  entry(sid) {
    let e = this.calls.get(sid);
    if (e) return e;
    const call = new VoiceCall({
      send: (m) => fetch('/api/rtc', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ sid, m }) })
        .then((r) => { if (!r.ok) throw new Error(); })
        .catch(() => { call.cleanup(); this.drop(sid); }),
      onState: (st, info) => this.onCallState(sid, st, info),
      getStream: async () => { await this.ensureAudio(); return this.streamFor(sid); },
      onTrack: (stream) => this.addRemote(sid, stream),
    });
    e = { call, dest: null, src: null };
    this.calls.set(sid, e);
    return e;
  }

  drop(sid) {
    const e = this.calls.get(sid);
    if (!e) return;
    if (e.src) try { e.src.disconnect(); } catch {}
    if (this.meters) this.meters.delete(sid);
    this.calls.delete(sid);
    if (this.incoming === sid) this.incoming = null;
    this.render();
  }

  onCallState(sid, st, info) {
    if (st === 'idle' || st === 'error') {
      this.drop(sid);
      if (st === 'error' && info) toast(info);
    }
    this.render();
  }

  // start: herkesi arar (görüşmeyi bu bilgisayar başlatır).
  async start() {
    try {
      await this.ensureAudio();
    } catch (e) {
      toast(e.message);
      return;
    }
    this.on = true;
    for (const p of (state && state.sessions) || []) {
      const e = this.entry(p.id);
      if (e.call.state === 'idle') e.call.start();
      else if (e.call.state === 'incoming') e.call.accept();
    }
    this.render();
  }

  async acceptIncoming() {
    const sid = this.incoming;
    this.incoming = null;
    try {
      await this.ensureAudio();
    } catch (e) {
      toast(e.message);
      if (sid != null && this.calls.get(sid)) this.calls.get(sid).call.reject();
      return;
    }
    this.on = true;
    if (sid != null && this.calls.get(sid)) this.calls.get(sid).call.accept();
    this.render();
  }

  rejectIncoming() {
    const sid = this.incoming;
    this.incoming = null;
    if (sid != null && this.calls.get(sid)) this.calls.get(sid).call.reject();
    this.render();
  }

  hangup() {
    for (const [, e] of this.calls) e.call.hangup();
    this.calls.clear();
    this.on = false;
    this.incoming = null;
    if (this.mic) for (const t of this.mic.getTracks()) t.stop();
    if (this.meterTimer) clearInterval(this.meterTimer);
    this.meterTimer = null;
    this.meters = null;
    if (this.speaking) fetch('/api/speaking', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"ids":[]}' }).catch(() => {});
    this.speaking = '';
    if (this.ctx) this.ctx.close().catch(() => {});
    this.ctx = this.mic = this.micGain = null;
    this.muted = false;
    this.render();
  }

  toggleMute() {
    this.muted = !this.muted;
    if (this.micGain) this.micGain.gain.value = this.muted ? 0 : 1;
    return this.muted;
  }

  handle(sid, m) {
    if (!m || typeof m.type !== 'string') return;
    if (m.type === 'offer') {
      const e = this.entry(sid);
      e.call.handle(m).then(() => {
        if (this.on) e.call.accept(); // görüşme açık: katılmak isteyen doğrudan girer
        else if (this.incoming == null) this.incoming = sid;
        else e.call.reject();
        this.render();
      });
      return;
    }
    const e = this.calls.get(sid);
    if (e) e.call.handle(m);
  }

  // Yeni katılan kişi: görüşme açıksa o da aranır; ayrılan kişinin bağlantısı kapanır.
  syncSessions(list) {
    const ids = new Set(list.map((p) => p.id));
    for (const sid of [...this.calls.keys()]) if (!ids.has(sid)) { this.calls.get(sid).call.cleanup(); this.drop(sid); }
    for (const p of list) {
      if (this.known.has(p.id)) continue;
      this.known.add(p.id);
      if (this.on && !this.calls.has(p.id)) this.entry(p.id).call.start();
    }
  }

  render() {
    const btn = $('hCall');
    const active = this.on;
    btn.classList.toggle('danger', active);
    if (!panelMode) btn.textContent = active ? L('Görüşmeyi kapat') : L('Görüşmeyi başlat');
    $('hMute').classList.toggle('hidden', !active);
    if (!active) $('hMute').textContent = L('Sessize al');
    const bar = $('hCallBar');
    // Sağ alttaki panel de görsün: gelen istek uygulamaya bildirilir.
    if (this.incoming !== this.reported) {
      this.reported = this.incoming;
      fetch('/api/call/state', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ sid: this.incoming == null ? -1 : this.incoming }) }).catch(() => {});
    }
    if (this.incoming != null) {
      const p = ((state && state.sessions) || []).find((x) => x.id === this.incoming);
      $('hCallText').textContent = (p ? p.name : L('Bağlanan kişi')) + L(' sesli görüşme başlatmak istiyor.');
      $('hAccept').classList.remove('hidden');
      $('hReject').textContent = L('Reddet');
      bar.classList.remove('hidden');
      try { new Notification(L('Meetdesk'), { body: $('hCallText').textContent }); } catch {}
    } else {
      bar.classList.add('hidden');
    }
    if (state) renderSessions(state.sessions || []);
  }
}

const conf = new Conference();
if (panelMode) {
  // Sesli görüşme ana pencerede yürür (iki pencere aynı aramayı yanıtlamasın). Gelen istek
  // panelde de görünür; Kabul et / Reddet ana penceredeki görüşmeye iletilir.
  $('hCall').textContent = L('Ana pencerede aç');
  $('hCall').onclick = () => api('ui/main').catch(() => {});
}
function renderPanelCall(s) {
  if (!panelMode) return;
  const ci = s.callIn;
  $('hCallBar').classList.toggle('hidden', !ci);
  if (ci) {
    $('hCallText').textContent = L("{0} sesli görüşme başlatmak istiyor.", ci.name);
    $('hAccept').classList.remove('hidden');
    $('hReject').textContent = L('Reddet');
  }
}

if (!panelMode) $('hCall').onclick = () => { if (conf.on) conf.hangup(); else conf.start(); };
$('hMute').onclick = (e) => { e.target.textContent = conf.toggleMute() ? L('Sesi aç') : L('Sessize al'); };
$('hAccept').onclick = () => (panelMode ? api('call/answer', { accept: true }) : Promise.resolve(conf.acceptIncoming())).catch((e) => toast(e.message));
$('hReject').onclick = () => (panelMode ? api('call/answer', { accept: false }) : Promise.resolve(conf.rejectIncoming())).catch((e) => toast(e.message));

(function rtcEvents() {
  if (panelMode) return;
  const es = new EventSource('/api/rtc/events');
  es.onmessage = (e) => {
    let m;
    try { m = JSON.parse(e.data); } catch { return; }
    if (m && m.ctl === 'accept') { if (conf.incoming != null) conf.acceptIncoming(); return; }
    if (m && m.ctl === 'reject') { if (conf.incoming != null) conf.rejectIncoming(); return; }
    if (m && typeof m.sid === 'number') conf.handle(m.sid, m.m);
  };
})();

// Şifre doluysa doğrudan bağlanılır, boşsa istek gider: düğme metni buna göre.
function syncConnectLabel() {
  $('connectBtn').textContent = $('remotePw').value ? L('Bağlan') : L('Bağlantı isteği gönder');
}
$('remotePw').addEventListener('input', syncConnectLabel);
syncConnectLabel();
$('shareWinPill').addEventListener('click', () => setTab('privacy'));

// ---- Sohbet çevirisi ----
// Uygulamada Google'a Go üzerinden gidilir: API anahtarı Go'da kalır, sayfaya gelmez.
ChatTr.backend = async (text, to) => {
  const r = await fetch('/api/translate', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text, to }) });
  if (!r.ok) throw new Error(await r.text());
  return { ...(await r.json()), via: 'google' };
};
function trVia() {
  const v = ChatTr.via() || (ChatTr.hasBuiltin() ? 'browser' : 'google');
  return v === 'browser' ? L('Tarayıcının kendi çeviricisi (cihazda, sınırsız)')
    : state && state.translateKey ? L('Google (API anahtarınla)') : L('Google (anahtarsız)');
}
function syncTr() {
  $('chatTr').checked = ChatTr.enabled();
  $('trSet').classList.toggle('hidden', !ChatTr.enabled());
}
syncTr();
$('chatTr').onchange = (e) => { ChatTr.setEnabled(e.target.checked); syncTr(); };
function trShow(msg, kind) { const m = $('trMsg'); m.textContent = msg || ''; m.className = 'tr-msg' + (kind ? ' ' + kind : ''); }
function openTr() {
  $('trVia').textContent = trVia();
  $('trKey').value = '';
  $('trKey').placeholder = state && state.translateKey ? L('Anahtar kayıtlı · değiştirmek için yenisini yaz') : L('Google Cloud API anahtarı (isteğe bağlı)');
  $('trDel').classList.toggle('hidden', !(state && state.translateKey));
  trShow('');
  $('trModal').classList.remove('hidden');
  $('trKey').focus();
}
const closeTr = () => $('trModal').classList.add('hidden');
$('trSet').onclick = openTr;
$('trClose').onclick = closeTr;
$('trModal').onclick = (e) => { if (e.target === $('trModal')) closeTr(); };
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !$('trModal').classList.contains('hidden')) closeTr(); });
async function saveTrKey(key) {
  $('trSave').disabled = $('trDel').disabled = true;
  trShow(key ? L('Anahtar deneniyor…') : '');
  try {
    await api('settings', { translateKey: key });
    trShow(key ? L('Kaydedildi. Tarayıcının çeviricisi yoksa resmi Google çevirisi kullanılacak.') : L('Anahtar silindi.'), 'ok');
    $('trKey').value = '';
    $('trDel').classList.toggle('hidden', !key);
    setTimeout(() => { $('trVia').textContent = trVia(); }, 300);
  } catch (err) {
    trShow(err.message, 'err');
  } finally {
    $('trSave').disabled = $('trDel').disabled = false;
  }
}
$('trForm').onsubmit = (e) => { e.preventDefault(); const k = $('trKey').value.trim(); if (!k) { trShow(L('Önce anahtarı yaz.'), 'err'); return; } saveTrKey(k); };
$('trDel').onclick = () => saveTrKey('');
