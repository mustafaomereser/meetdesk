'use strict';

// Sohbetin otomatik çevirisi. Sohbetteki "Otomatik çevir" anahtarı açıkken gelen her mesaj
// arayüzün diline (window.LANG) çevrilir; tercih bu tarayıcıda saklanır. Sıra:
//  1) Tarayıcının kendi çeviricisi (Chrome/Edge Translator API): cihazda, sınırsız, mesaj dışarı çıkmaz.
//  2) ChatTr.backend (uygulamada Go: API anahtarı varsa resmi Google, yoksa anahtarsız adres).
//  3) Anahtarsız Google adresi (izleme sayfası; anahtar karşı tarafa hiç gitmez).
// Kendi mesajların ve zaten senin dilinde olanlar çevrilmez.
(() => {
  const KEY = 'chatTr';
  const cache = new Map(); // "dil\0metin" -> {text, src, via}
  const items = new Set(); // çevrilebilir mesaj öğeleri
  const to = () => (window.LANG || 'tr');
  let detector = null;
  const translators = new Map();
  let lastVia = '';

  async function builtin(text, target) {
    if (!('Translator' in self) || !('LanguageDetector' in self)) return null;
    try {
      detector = detector || (await LanguageDetector.create());
      const [best] = await detector.detect(text);
      if (!best || best.confidence < 0.6) return null;
      const src = best.detectedLanguage.split('-')[0];
      if (src === target) return { text, src, via: 'browser' };
      const pair = src + '>' + target;
      let t = translators.get(pair);
      if (!t) {
        const av = await Translator.availability({ sourceLanguage: src, targetLanguage: target });
        if (av === 'unavailable') return null;
        t = await Translator.create({ sourceLanguage: src, targetLanguage: target });
        translators.set(pair, t);
      }
      return { text: await t.translate(text), src, via: 'browser' };
    } catch {
      return null;
    }
  }

  async function google(text, target) {
    const u = 'https://translate.googleapis.com/translate_a/single?client=gtx&sl=auto&dt=t&tl=' + encodeURIComponent(target) + '&q=' + encodeURIComponent(text);
    const r = await fetch(u);
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const j = await r.json();
    const out = (j[0] || []).map((s) => s && s[0]).filter(Boolean).join('');
    if (!out) throw new Error('boş');
    return { text: out, src: j[2] || '', via: 'google' };
  }

  async function translate(text) {
    const target = to();
    const ck = target + '\0' + text;
    if (cache.has(ck)) return cache.get(ck);
    const ok = (r) => (r && typeof r.text === 'string' && r.text ? r : null);
    // Model ilk kez iniyorsa bekletmez: 5 sn'de bitmezse Google'a geçilir, model arkada iner.
    let r = ok(await Promise.race([builtin(text, target), new Promise((res) => setTimeout(() => res(null), 5000))]));
    if (!r && ChatTr.backend) r = ok(await ChatTr.backend(text, target).catch(() => null));
    if (!r) r = ok(await google(text, target).catch(() => null));
    if (r) { cache.set(ck, r); lastVia = r.via; ChatTr.onVia && ChatTr.onVia(lastVia); }
    return r;
  }

  // langName: 'de' -> 'Almanca' / 'German' (arayüzün dilinde).
  function langName(code) {
    if (!code) return '';
    try { return new Intl.DisplayNames([to()], { type: 'language' }).of(code) || ''; } catch { return ''; }
  }

  // fromTr: Türkçe ayrılma eki: Almanca -> Almancadan, İngilizce -> İngilizceden, Portekizcesi -> Portekizcesinden.
  function fromTr(name) {
    const v = (name.match(/[aeıioöuü](?=[^aeıioöuü]*$)/i) || ['a'])[0].toLowerCase();
    const back = 'aıou'.includes(v);
    const last = name.slice(-1).toLowerCase();
    if (/(s[ıiuü])$/i.test(name)) return name + (back ? 'ndan' : 'nden');
    if ('aeıioöuü'.includes(last)) return name + (back ? 'dan' : 'den');
    return name + ('çfhkpsşt'.includes(last) ? (back ? 'tan' : 'ten') : (back ? 'dan' : 'den'));
  }

  const same = (src) => !src || src.split('-')[0] === to();

  function paint(el) {
    const d = el._tr;
    const note = el._trNote;
    if (!ChatTr.enabled() || !d.res || same(d.res.src) || d.res.text === d.text) {
      el.textContent = d.text;
      if (note) note.remove();
      el._trNote = null;
      return;
    }
    el.textContent = d.orig ? d.text : d.res.text;
    let n = note;
    if (!n) {
      n = document.createElement('button');
      n.type = 'button';
      n.className = 'msg-tr';
      n.onclick = () => { d.orig = !d.orig; paint(el); };
      el.after(n);
      el._trNote = n;
    }
    const from = langName(d.res.src);
    n.textContent = from
      ? (d.orig ? L('Orijinal: {0} · Çeviriyi göster', from)
        : to() === 'tr' ? fromTr(from) + ' çevrildi · Orijinali göster' : L('{0} dilinden çevrildi · Orijinali göster', from))
      : (d.orig ? L('Çeviriyi göster') : L('Çevrildi · Orijinali göster'));
  }

  async function run(el) {
    const d = el._tr;
    if (!ChatTr.enabled() || d.res || d.busy) { paint(el); return; }
    d.busy = true;
    d.res = await translate(d.text);
    d.busy = false;
    if (el.isConnected) paint(el);
  }

  window.ChatTr = {
    backend: null,
    onVia: null,
    enabled() { try { return localStorage.getItem(KEY) === '1'; } catch { return false; } },
    setEnabled(on) {
      try { on ? localStorage.setItem(KEY, '1') : localStorage.removeItem(KEY); } catch {}
      for (const el of items) { if (!el.isConnected) items.delete(el); else run(el); }
    },
    // apply: mesaj öğesini kaydeder; anahtar açıksa çevirir. Kendi mesajın için çağırma.
    apply(el, text) {
      if (!text || !text.trim()) return;
      el._tr = { text, res: null, orig: false };
      const ck = to() + '\0' + text;
      if (cache.has(ck)) el._tr.res = cache.get(ck);
      items.add(el);
      run(el);
    },
    via() { return lastVia; },
    hasBuiltin() { return 'Translator' in self && 'LanguageDetector' in self; },
  };
})();
