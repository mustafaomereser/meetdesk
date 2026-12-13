'use strict';

// Baloncuk ipucu (tooltip): uygulamada ve izleme sayfasında tarayıcının sade title ipucu yerine.
// - title taşıyan öğenin title'ı üstüne gelince data-tip'e taşınır (sonradan değişen title da).
// - Öğenin üstünde (yer yoksa altında) çıkar; data-tip-at taşıyan alt öğe varsa ona hizalanır.
// - Dokunmatikte yalnızca data-tip-touch taşıyanlar (ör. açılamayan seçenek) dokununca 3 sn görünür.
(() => {
  let box = null, cur = null, showT = 0, hideT = 0;
  function ensure() {
    if (box) return box;
    box = document.createElement('div');
    box.className = L('tip hidden');
    box.id = 'tip';
    box.setAttribute('role', 'tooltip');
    document.body.append(box);
    return box;
  }
  // title -> data-tip; ikon düğmesi adsız kalmasın diye aria-label korunur.
  function adopt(t) {
    const v = t.getAttribute('title');
    if (v == null) return;
    t.removeAttribute('title');
    if (!v.trim()) return;
    t.dataset.tip = v;
    if (!t.hasAttribute('aria-label') && !t.textContent.trim()) t.setAttribute('aria-label', v);
  }
  function find(node) {
    for (let n = node; n && n.nodeType === 1; n = n.parentElement) {
      if (n.hasAttribute('title')) adopt(n);
      if (n.dataset && n.dataset.tip) return n;
    }
    return null;
  }
  function show(t) {
    const b = ensure();
    cur = t;
    b.textContent = t.dataset.tip;
    b.classList.remove('hidden', 'below');
    const at = (t.querySelector('[data-tip-at]') || t).getBoundingClientRect();
    const w = b.offsetWidth, h = b.offsetHeight;
    let x = Math.max(8, Math.min(at.left + at.width / 2 - w / 2, innerWidth - w - 8));
    let y = at.top - h - 10;
    if (y < 8) { y = at.bottom + 10; b.classList.add('below'); }
    b.style.left = x + 'px';
    b.style.top = y + 'px';
    b.style.setProperty('--ax', Math.max(12, Math.min(at.left + at.width / 2 - x, w - 12)) + 'px');
  }
  function hide() {
    cur = null;
    clearTimeout(showT);
    clearTimeout(hideT);
    if (box) box.classList.add('hidden');
  }
  window.hideTip = hide;
  document.addEventListener('pointerover', (e) => {
    if (e.pointerType === 'touch') return;
    const t = find(e.target);
    if (t === cur) return;
    clearTimeout(showT);
    if (!t) { if (cur) hide(); return; }
    // Bir baloncuk açıkken yandakine geçince bekletmeden; ilk açılışta kısa bekleme.
    if (cur) show(t);
    else showT = setTimeout(() => show(t), 350);
  });
  document.addEventListener('pointerdown', (e) => {
    const t = find(e.target);
    if (e.pointerType !== 'touch' || !t || !('tipTouch' in t.dataset)) { hide(); return; }
    show(t);
    clearTimeout(hideT);
    hideT = setTimeout(hide, 3000);
  }, true);
  document.addEventListener('scroll', () => cur && hide(), true);
  addEventListener('blur', hide);
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && cur) hide(); });
  // Klavyeyle gezen de görsün.
  document.addEventListener('focusin', (e) => {
    const t = find(e.target);
    if (t && e.target.matches(':focus-visible')) show(t);
    else if (cur) hide();
  });
})();
