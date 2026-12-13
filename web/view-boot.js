'use strict';

// ---- ayarlar: açılır listeler gruplu düğme ----
// Liste gizli kalır (değeri ve onchange'i olduğu gibi çalışır); düğmeler ona yazar. Kod listenin
// değerini değiştirince (sel.value = ...) düğmeler de güncellenir.
(function segmentSelects() {
  const desc = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value');
  for (const sel of document.querySelectorAll('.vset-pop select:not([data-plain])')) {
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
  else showOverlay(L('Bağlantı bilgisi bulunamadı. Bu pencereyi ana pencereden açmalısın.'), true);
})();
