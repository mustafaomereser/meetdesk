'use strict';

// Dil sistemi. Türkçe metinler anahtardır; İngilizce karşılıklar web/i18n-en.js'te.
// - L('metin {0}', x): koddan çeviri (yer tutucular doldurulur).
// - Sayfadaki metinler ve ipuçları (title, placeholder, aria-label, data-tip) kendiliğinden
//   çevrilir; sonradan eklenen ya da değişen metinler de (MutationObserver). translate="no"
//   taşıyan öğelerin içine (ad, sohbet mesajı, dosya adı) dokunulmaz.
// - Go'dan gelen "%d dosya" gibi biçimli mesajlar kalıpla eşlenir.
// Dil: uygulamada Ayarlar'dan (Go tarafı, state.lang), izleme sayfasında menüden; seçilmemişse
// tarayıcının dili (Türkçe değilse İngilizce).
(() => {
  const saved = (() => { try { return localStorage.getItem('lang'); } catch { return null; } })();
  const lang = saved === 'tr' || saved === 'en' ? saved : /^tr\b/i.test(navigator.language || '') ? 'tr' : 'en';
  window.LANG = lang;
  document.documentElement.lang = lang;
  const dict = lang === 'en' ? (window.I18N_EN || {}) : {};
  const pats = [];
  if (lang === 'en') {
    const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    for (const [k, v] of Object.entries(dict)) {
      if (!/%[sd]|\{\d\}/.test(k)) continue;
      const re = new RegExp('^' + esc(k).replace(/%%/g, '%').replace(/%s|\\\{\d\\\}/g, '(.+?)').replace(/%d/g, '(-?\\d+)') + '$');
      let i = 0;
      // Çıktıdaki yer: %s sırayla, {n} numarayla. Yakalanan parçalar da çevrilir (iç içe hata).
      const order = [];
      v.replace(/%%/g, '%').replace(/%[sd]|\{(\d)\}/g, (m, n) => { order.push(n === undefined ? i++ : +n); return m; });
      const parts = v.replace(/%%/g, '%').split(/%[sd]|\{\d\}/);
      pats.push([re, parts, order]);
    }
  }
  function tr(s) {
    if (lang === 'tr' || typeof s !== 'string') return s;
    const v = dict[s];
    if (v !== undefined) return v;
    const k = s.trim();
    if (k !== s && dict[k] !== undefined) return s.replace(k, dict[k]);
    for (const [re, parts, order] of pats) {
      const m = re.exec(k);
      if (!m) continue;
      const g = m.slice(1).map((x) => tr(x));
      return s.replace(k, parts.map((p, j) => p + (j < order.length ? g[order[j]] ?? '' : '')).join(''));
    }
    // Birleştirilmiş mesaj ("A: B", "A; B"): parçaları ayrı ayrı çevir.
    const bits = k.split(/(: |; | — )/);
    if (bits.length > 1) {
      const t = bits.map((b, j) => (j % 2 ? b : tr(b))).join('');
      if (t !== k) return s.replace(k, t);
    }
    return s;
  }
  window.L = (s, ...args) => {
    let r = tr(s);
    if (args.length) r = r.replace(/\{(\d)\}/g, (m, i) => (args[i] !== undefined ? args[i] : m));
    return r;
  };
  if (lang === 'tr') return;

  const ATTRS = ['title', 'placeholder', 'aria-label', 'data-tip', 'alt', 'label', 'data-s'];
  const skip = (el) => !el || el.closest('[translate="no"],script,style,textarea,[contenteditable="true"]');
  function textNode(n) {
    if (!n.nodeValue || !/[A-Za-zÇĞİÖŞÜçğıöşü]/.test(n.nodeValue) || skip(n.parentElement)) return;
    const v = tr(n.nodeValue);
    if (v !== n.nodeValue) n.nodeValue = v;
  }
  function attrs(el) {
    if (skip(el)) return;
    for (const a of ATTRS) {
      const v = el.getAttribute(a);
      if (v) { const t = tr(v); if (t !== v) el.setAttribute(a, t); }
    }
  }
  function walk(root) {
    if (root.nodeType === 3) { textNode(root); return; }
    if (root.nodeType !== 1) return;
    attrs(root);
    const it = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT);
    for (let n = it.nextNode(); n; n = it.nextNode()) n.nodeType === 3 ? textNode(n) : attrs(n);
  }
  const start = () => {
    walk(document.documentElement);
    document.title = tr(document.title);
    new MutationObserver((ms) => {
      for (const m of ms) {
        if (m.type === 'characterData') textNode(m.target);
        else if (m.type === 'attributes') attrs(m.target);
        else for (const n of m.addedNodes) walk(n);
      }
    }).observe(document.documentElement, { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ATTRS });
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start);
  else start();
})();
