// Meetdesk buluşma sunucusu (Cloudflare Workers + Durable Object).
//
// Görevi: kalıcı cihaz ID'si vermek, kimin çevrimiçi olduğunu bilmek ve bağlanmak isteyen
// kişiye hedef cihazın o anki tünel adresini iletmek. Görüntü, klavye/fare ve ŞİFRE buradan
// geçmez: şifre doğrulaması hedef cihazda, tünel üzerinden yapılır.
//
//   POST /register            {secret}            -> {id}
//   GET  /host?id=..          (WebSocket, Authorization: Bearer <secret>)  cihazın kalıcı bağlantısı
//        cihaz -> sunucu: {t:"hello", avail, watch:[id]}  {t:"avail", on}  {t:"watch", ids:[id]}  {t:"url", req, url|err}
//        sunucu -> cihaz: {t:"open", req}  {t:"presence", s:{id: bool}}
//        Çevrimiçi bilgisi sorgulanmaz, değişince izleyenlere gönderilir (kota dostu).
//   GET  /status?ids=a,b,c                        -> {a:true, b:false}
//   POST /connect             {id}                -> {url}   (cihaza "tünel aç" der, adresi bekler)
//   POST /rename              {id, secret, newId} -> {id}    (newId boşsa rastgele yeni ID)
//   POST /signal              {id, sdp}           -> {sdp}   (WebRTC teklifini cihaza iletir, yanıtı döner)
//   POST /wake                {id, key, macs}     -> {sent}  (uyuyan cihaz için aynı ağdaki açık cihazlara sinyal göndertir)
//        sunucu -> cihaz: {t:"wake", macs}. Anahtarı yalnızca cihaza daha önce sabit şifreyle bağlanan bilir;
//        burada anahtarın ve cihazın son ağ adresinin özetleri durur (cihaz uyandırmaya izin veriyorsa).
//
// Takımlar (cihaz bağlantısı üzerinden, kimliği doğrulanmış cihazlar):
//        cihaz -> sunucu: {t:"team", op:"create"|"join"|"leave"|"kick"|"delete"|"code", req, name, code, tid, id}
//        sunucu -> cihaz: {t:"team-res", req, err?}  {t:"teams", list:[{tid, name, code, owner, members:[{id, label}]}]}
//        Takım üyeleri birbirinin cihazlarını listede görür; davet kodunu bilen katılır.
//
// ID biçimi: 9 haneli sayı (rastgele) ya da kullanıcının seçtiği ad (harfle başlar,
// küçük harf/rakam/tire, 4-24 karakter; ör. "ofis-pc").

import { ASSETS } from "./assets.js";

const PING_STALE_MS = 100_000; // cihaz 30 sn'de bir ping atar; bu kadar sessizse çevrimdışı say
const CONNECT_WAIT_MS = 40_000;

export default {
  async fetch(req, env) {
    return env.HUB.get(env.HUB.idFromName("hub")).fetch(req);
  },
};

function json(obj, status = 200) {
  return new Response(JSON.stringify(obj), {
    status,
    headers: { "Content-Type": "application/json", "Cache-Control": "no-store" },
  });
}

async function sha256hex(s) {
  const d = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s));
  return [...new Uint8Array(d)].map((b) => b.toString(16).padStart(2, "0")).join("");
}

function sameString(a, b) {
  if (a.length !== b.length) return false;
  let r = 0;
  for (let i = 0; i < a.length; i++) r |= a.charCodeAt(i) ^ b.charCodeAt(i);
  return r === 0;
}

const validId = (s) => typeof s === "string" && (/^[1-9]\d{8}$/.test(s) || /^[a-z][a-z0-9-]{2,22}[a-z0-9]$/.test(s));
const RESERVED = new Set(["admin", "root", "remotedesk", "support", "destek", "help", "test", "system", "server"]);

const TEAM_MAX_PER_DEVICE = 10;
const TEAM_MAX_MEMBERS = 50;
const CODE_CHARS = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"; // karışan harfler (0/O, 1/I) yok

function randomCode(n) {
  const buf = new Uint8Array(n);
  crypto.getRandomValues(buf);
  let s = "";
  for (const b of buf) s += CODE_CHARS[b % CODE_CHARS.length];
  return s;
}

const cleanText = (s, max) =>
  typeof s === "string" ? s.replace(/[\u0000-\u001f\u007f]/g, "").trim().slice(0, max) : "";

export class Hub {
  constructor(state, env) {
    this.state = state;
    this.dev = env && env.DEV === "1"; // yerel test: tünelsiz (127.0.0.1) adreslere izin ver
    this.pending = new Map(); // istek no -> resolve
    this.hits = new Map(); // hız sınırı sayaçları (bellekte; uyuyunca sıfırlanır)
    this.seq = 0;
    state.setWebSocketAutoResponse(new WebSocketRequestResponsePair("ping", "pong"));
  }

  // limited: anahtar başına `max` istek / `windowMs`.
  limited(key, max, windowMs) {
    const now = Date.now();
    if (this.hits.size > 5000) {
      for (const [k, v] of this.hits) if (now - v.t > v.w) this.hits.delete(k);
    }
    const h = this.hits.get(key);
    if (!h || now - h.t > windowMs) {
      this.hits.set(key, { t: now, n: 1, w: windowMs });
      return false;
    }
    return ++h.n > max;
  }

  online(id, except) {
    const now = Date.now();
    for (const ws of this.state.getWebSockets(id)) {
      if (ws === except) continue; // kapanmakta olan bağlantı
      const att = ws.deserializeAttachment() || {};
      if (!att.avail) continue;
      const ping = this.state.getWebSocketAutoResponseTimestamp(ws);
      const seen = Math.max(att.at || 0, ping ? ping.getTime() : 0);
      if (now - seen < PING_STALE_MS) return ws;
    }
    return null;
  }

  async fetch(req) {
    const url = new URL(req.url);
    const ip = req.headers.get("CF-Connecting-IP") || "?";
    try {
      switch (url.pathname) {
        case "/register":
          return await this.register(req, ip);
        case "/host":
          return await this.host(req, url, ip);
        case "/status":
          return this.status(url, ip);
        case "/connect":
          return await this.connect(req, ip);
        case "/rename":
          return await this.rename(req, ip);
        case "/wake":
          return await this.wake(req, ip);
        case "/signal":
          return await this.signal(req, ip);
        case "/":
          return new Response("Meetdesk hub\n");
      }
      if (url.pathname.startsWith("/c/")) return this.browserPage(url);
      return json({ error: "bulunamadı" }, 404);
    } catch (e) {
      return json({ error: "sunucu hatası" }, 500);
    }
  }

  async register(req, ip) {
    if (req.method !== "POST") return json({ error: "yöntem" }, 405);
    if (this.limited("reg:" + ip, 10, 3600_000)) return json({ error: "Çok fazla kayıt denemesi." }, 429);
    const body = await req.json().catch(() => null);
    const secret = body && body.secret;
    if (typeof secret !== "string" || secret.length < 32 || secret.length > 128) {
      return json({ error: "geçersiz istek" }, 400);
    }
    const hash = await sha256hex(secret);
    for (let i = 0; i < 20; i++) {
      const buf = new Uint32Array(1);
      crypto.getRandomValues(buf);
      const id = String(100_000_000 + (buf[0] % 900_000_000));
      if ((await this.state.storage.get("dev:" + id)) === undefined) {
        await this.state.storage.put("dev:" + id, { hash, created: Date.now() });
        return json({ id });
      }
    }
    return json({ error: "ID üretilemedi" }, 503);
  }

  // Tarayıcıdan bağlanma: https://<hub>/c/<id> izleme sayfasının kendisini sunar (uygulamadaki
  // izleme penceresiyle aynı dosyalar, build-assets.mjs ile paketlenir). Sayfa şifreyi sorar ve
  // önce doğrudan (WebRTC, el sıkışma /signal) bağlanır; olmazsa cihazdan tünel ister (/connect).
  // Şifre ve görüntü bu sunucudan geçmez.
  browserPage(url) {
    const rest = decodeURIComponent(url.pathname.slice(3));
    const asset = ASSETS[rest];
    const headers = { "Cache-Control": "no-store", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff" };
    if (asset && rest !== "view.html") {
      const body = asset.b64 ? Uint8Array.from(atob(asset.body), (c) => c.charCodeAt(0)) : asset.body;
      // Adresteki özet bu içeriğe aitse dosya hiç değişmez (değişince adresi de değişir):
      // tarayıcı saklasın, her girişte yeniden indirmesin. Özetsiz ya da eski özetli istek saklanmaz.
      const cache = asset.v && url.searchParams.get("v") === asset.v ? "public, max-age=31536000, immutable"
        : rest === "icon.png" ? "public, max-age=86400" : "no-store";
      return new Response(body, { headers: { ...headers, "Cache-Control": cache, "Content-Type": asset.type } });
    }
    const id = rest.replace(/\s+/g, "").toLowerCase();
    if (!validId(id)) return new Response("Geçersiz ID", { status: 404 });
    // ID doğrulandı (yalnızca rakam, küçük harf, tire): sayfaya güvenle yazılabilir.
    const html = ASSETS["view.html"].body.replace("<head>", `<head>
  <script>window.__MEETDESK_HUB_ID = ${JSON.stringify(id)};</script>`);
    return new Response(html, { headers: { ...headers, "Content-Type": "text/html; charset=utf-8" } });
  }

  // signal: WebRTC el sıkışması. Teklif cihaza iletilir, cihazın yanıtı döner. Bağlantı
  // başına tek istek; sonrasında görüntü ve ses iki bilgisayar arasında doğrudan akar.
  async signal(req, ip) {
    if (req.method !== "POST") return json({ error: "yöntem" }, 405);
    const body = await req.json().catch(() => null);
    const id = body && body.id;
    const sdp = body && body.sdp;
    const web = !!(body && body.web); // tarayıcıdan (sunucunun /c/ sayfası); cihaz izin vermeyebilir
    if (!validId(id) || typeof sdp !== "string" || sdp.length > 16000) return json({ error: "Geçersiz istek." }, 400);
    if (this.limited("cn:" + ip, 20, 60_000) || this.limited("ct:" + id, 30, 60_000)) {
      return json({ error: "Çok fazla deneme. Biraz sonra tekrar dene." }, 429);
    }
    const ws = this.online(id);
    if (!ws) return json({ error: "Bu cihaz çevrimdışı ya da ID yanlış." }, 404);
    // Eski sürümler tarayıcıdan gelen isteği ayırt edemez ("tarayıcıdan erişim" ayarını
    // uygulayamaz): onlara tarayıcıdan doğrudan bağlantı açılmaz, sayfa tünel yoluna geçer.
    if (web && !((ws.deserializeAttachment() || {}).caps || []).includes("web-signal")) {
      return json({ error: "Bu cihaz eski sürüm; alternatif yol kullanılacak.", fallback: true }, 409);
    }
    const reqNo = "s" + String(++this.seq) + "-" + Date.now();
    const answer = new Promise((resolve) => {
      this.pending.set(reqNo, resolve);
      setTimeout(() => resolve(null), 15_000);
    });
    try {
      ws.send(JSON.stringify({ t: "signal", req: reqNo, sdp, web }));
    } catch {
      this.pending.delete(reqNo);
      return json({ error: "Bu cihaz çevrimdışı." }, 404);
    }
    const m = await answer;
    this.pending.delete(reqNo);
    if (!m) return json({ error: "Karşı cihaz yanıt vermedi." }, 504);
    if (m.denied) return json({ error: m.err || "Karşı cihaz bağlantıyı kabul etmiyor." }, 403);
    if (m.err || typeof m.sdp !== "string") return json({ error: m.err || "Doğrudan bağlantı kurulamadı." }, 502);
    return json({ sdp: m.sdp });
  }

  // netKey: cihazın ağının özeti. Aynı ağdaki cihazlar internete aynı adresten çıkar (IPv6'da
  // aynı /64). Adresin kendisi saklanmaz; özet, bu sunucuya özel rastgele bir tuzla alınır.
  async netKey(ip) {
    if (!this.salt) {
      this.salt = await this.state.storage.get("salt");
      if (!this.salt) {
        this.salt = randomCode(32);
        await this.state.storage.put("salt", this.salt);
      }
    }
    let net = ip;
    if (ip.includes(":")) {
      const [head, tail] = ip.split("::");
      const a = head ? head.split(":") : [];
      const b = tail ? tail.split(":") : [];
      const full = tail === undefined ? a : [...a, ...Array(Math.max(0, 8 - a.length - b.length)).fill("0"), ...b];
      net = full.slice(0, 4).map((x) => x.replace(/^0+(?=.)/, "")).join(":");
    }
    return (await sha256hex(this.salt + "|" + net)).slice(0, 32);
  }

  // wake: uyuyan cihazla aynı ağda açık duran Meetdesk'lere uyandırma sinyali göndertir.
  async wake(req, ip) {
    if (req.method !== "POST") return json({ error: "yöntem" }, 405);
    const body = await req.json().catch(() => null);
    const id = body && body.id;
    const macs = body && body.macs;
    if (!validId(id) || typeof body.key !== "string" || body.key.length > 64 || !Array.isArray(macs) || !macs.length || macs.length > 4 ||
      !macs.every((m) => typeof m === "string" && /^([0-9a-f]{2}:){5}[0-9a-f]{2}$/.test(m))) {
      return json({ error: "Geçersiz istek." }, 400);
    }
    if (this.limited("wk:" + ip, 10, 60_000) || this.limited("wt:" + id, 10, 60_000)) {
      return json({ error: "Çok fazla deneme. Biraz sonra tekrar dene." }, 429);
    }
    const dev = await this.state.storage.get("dev:" + id);
    if (!dev || !dev.wk || !dev.net || !sameString(dev.wk, await sha256hex(body.key))) {
      return json({ error: "Bu cihaz uyandırmaya izin vermiyor ya da sabit şifresi değişmiş. Açıkken yeniden bağlan." }, 403);
    }
    const now = Date.now();
    const sent = new Set();
    for (const ws of this.state.getWebSockets()) {
      const att = ws.deserializeAttachment() || {};
      if (att.id === id || att.net !== dev.net || sent.has(att.id) || !(att.caps || []).includes("wake")) continue;
      const ping = this.state.getWebSocketAutoResponseTimestamp(ws);
      if (now - Math.max(att.at || 0, ping ? ping.getTime() : 0) >= PING_STALE_MS) continue;
      try { ws.send(JSON.stringify({ t: "wake", macs })); sent.add(att.id); } catch {}
      if (sent.size >= 3) break;
    }
    if (!sent.size) return json({ error: "Onunla aynı ağda açık başka bir Meetdesk yok; sinyali gönderecek kimse bulunamadı." }, 404);
    return json({ sent: sent.size });
  }

  // saveWake: cihazın uyandırma anahtarının özeti ve ağı (kapalıysa ikisi de silinir).
  async saveWake(id, wk, net) {
    const key = "dev:" + id;
    const dev = await this.state.storage.get(key);
    if (!dev) return;
    const on = typeof wk === "string" && /^[0-9a-f]{64}$/.test(wk);
    if (dev.wk === (on ? wk : undefined) && dev.net === (on ? net : undefined)) return;
    if (on) { dev.wk = wk; dev.net = net; } else { delete dev.wk; delete dev.net; }
    await this.state.storage.put(key, dev);
  }

  async rename(req, ip) {
    if (req.method !== "POST") return json({ error: "yöntem" }, 405);
    if (this.limited("rn:" + ip, 10, 3600_000)) return json({ error: "Çok fazla ID değişikliği. Bir saat sonra tekrar dene." }, 429);
    const body = await req.json().catch(() => null);
    if (!body || !validId(body.id) || typeof body.secret !== "string") return json({ error: "geçersiz istek" }, 400);
    const dev = await this.state.storage.get("dev:" + body.id);
    if (!dev || !sameString(dev.hash, await sha256hex(body.secret))) return json({ error: "yetkisiz" }, 401);

    let newId = typeof body.newId === "string" ? body.newId.trim().toLowerCase() : "";
    if (newId) {
      if (!validId(newId) || /^\d+$/.test(newId)) {
        return json({ error: "ID harfle başlamalı; küçük harf, rakam ve tire içerebilir (4-24 karakter)." }, 400);
      }
      if (RESERVED.has(newId)) return json({ error: "Bu ID kullanılamaz." }, 409);
      if (newId === body.id) return json({ id: newId });
      if ((await this.state.storage.get("dev:" + newId)) !== undefined) return json({ error: "Bu ID başkası tarafından alınmış." }, 409);
    } else {
      for (let i = 0; i < 20 && !newId; i++) {
        const buf = new Uint32Array(1);
        crypto.getRandomValues(buf);
        const id = String(100_000_000 + (buf[0] % 900_000_000));
        if ((await this.state.storage.get("dev:" + id)) === undefined) newId = id;
      }
      if (!newId) return json({ error: "ID üretilemedi" }, 503);
    }
    await this.state.storage.put("dev:" + newId, { hash: dev.hash, created: dev.created, renamed: Date.now() });
    await this.state.storage.delete("dev:" + body.id);
    await this.renameInTeams(body.id, newId);
    // Eski ID ile açık bağlantı kapanır; cihaz yeni ID ile yeniden bağlanır.
    for (const ws of this.state.getWebSockets(body.id)) {
      try { ws.close(4001, "id degisti"); } catch {}
    }
    return json({ id: newId });
  }

  async host(req, url, ip) {
    if (req.headers.get("Upgrade") !== "websocket") return json({ error: "websocket gerekli" }, 426);
    const id = url.searchParams.get("id");
    const auth = req.headers.get("Authorization") || "";
    const secret = auth.startsWith("Bearer ") ? auth.slice(7) : "";
    if (!validId(id) || !secret) return json({ error: "yetkisiz" }, 401);
    const dev = await this.state.storage.get("dev:" + id);
    if (!dev || !sameString(dev.hash, await sha256hex(secret))) return json({ error: "yetkisiz" }, 401);

    // Aynı cihazın eski bağlantısı kaldıysa kapat (yeniden bağlanma).
    for (const old of this.state.getWebSockets(id)) {
      try { old.close(4000, "yerine yenisi baglandi"); } catch {}
    }
    const net = await this.netKey(ip);
    const pair = new WebSocketPair();
    this.state.acceptWebSocket(pair[1], [id]);
    pair[1].serializeAttachment({ id, at: Date.now(), avail: false, watch: [], net });
    return new Response(null, { status: 101, webSocket: pair[0] });
  }

  // notify: id'nin çevrimiçi durumu değişti; onu izleyen cihazlara bildir.
  notify(id, on) {
    const msg = JSON.stringify({ t: "presence", s: { [id]: on } });
    for (const ws of this.state.getWebSockets()) {
      const att = ws.deserializeAttachment() || {};
      if (att.id !== id && Array.isArray(att.watch) && att.watch.includes(id)) {
        try { ws.send(msg); } catch {}
      }
    }
  }

  snapshot(ws, ids) {
    const s = {};
    for (const id of ids) s[id] = !!this.online(id);
    try { ws.send(JSON.stringify({ t: "presence", s })); } catch {}
  }

  status(url, ip) {
    if (this.limited("st:" + ip, 120, 60_000)) return json({ error: "Çok fazla istek." }, 429);
    const ids = (url.searchParams.get("ids") || "").split(",").filter(validId).slice(0, 50);
    const out = {};
    for (const id of ids) out[id] = !!this.online(id);
    return json(out);
  }

  async connect(req, ip) {
    if (req.method !== "POST") return json({ error: "yöntem" }, 405);
    const body = await req.json().catch(() => null);
    const id = body && body.id;
    if (!validId(id)) return json({ error: "Geçersiz ID." }, 400);
    // Hem isteyen IP'ye hem hedef cihaza sınır: tüneli sürekli uyandırıp yormak engellenir.
    if (this.limited("cn:" + ip, 20, 60_000) || this.limited("ct:" + id, 30, 60_000)) {
      return json({ error: "Çok fazla deneme. Biraz sonra tekrar dene." }, 429);
    }
    const ws = this.online(id);
    if (!ws) return json({ error: "Bu cihaz çevrimdışı ya da ID yanlış." }, 404);

    const reqNo = String(++this.seq) + "-" + Date.now();
    const answer = new Promise((resolve) => {
      this.pending.set(reqNo, resolve);
      setTimeout(() => resolve(null), CONNECT_WAIT_MS);
    });
    try {
      ws.send(JSON.stringify({ t: "open", req: reqNo }));
    } catch {
      this.pending.delete(reqNo);
      return json({ error: "Bu cihaz çevrimdışı." }, 404);
    }
    const m = await answer;
    this.pending.delete(reqNo);
    if (!m) return json({ error: "Karşı cihaz yanıt vermedi." }, 504);
    if (m.err || typeof m.url !== "string") return json({ error: m.err || "Karşı cihaz tünel açamadı." }, 502);
    const okUrl = /^https:\/\/[a-z0-9-]+\.trycloudflare\.com$/.test(m.url) ||
      (this.dev && /^http:\/\/127\.0\.0\.1:\d+$/.test(m.url));
    if (!okUrl) return json({ error: "Geçersiz adres." }, 502);
    return json({ url: m.url });
  }

  // ---- takımlar ----

  async teamsOf(id) {
    return (await this.state.storage.get("devteams:" + id)) || [];
  }

  async teamList(id) {
    const out = [];
    for (const tid of await this.teamsOf(id)) {
      const t = await this.state.storage.get("team:" + tid);
      if (!t || !t.members[id]) continue;
      out.push({
        tid, name: t.name, code: t.code, owner: t.owner === id,
        members: Object.entries(t.members).map(([mid, m]) => ({ id: mid, label: m.label || "", owner: t.owner === mid })),
      });
    }
    return out;
  }

  async pushTeams(id) {
    const list = await this.teamList(id);
    for (const ws of this.state.getWebSockets(id)) {
      try { ws.send(JSON.stringify({ t: "teams", list })); } catch {}
    }
  }

  // pushTeamMembers: takımın tüm çevrimiçi üyelerine güncel listeyi gönderir.
  async pushTeamMembers(ids) {
    for (const id of new Set(ids)) await this.pushTeams(id);
  }

  async renameInTeams(oldId, newId) {
    const tids = await this.teamsOf(oldId);
    if (!tids.length) return;
    const affected = [];
    for (const tid of tids) {
      const t = await this.state.storage.get("team:" + tid);
      if (!t || !t.members[oldId]) continue;
      t.members[newId] = t.members[oldId];
      delete t.members[oldId];
      if (t.owner === oldId) t.owner = newId;
      await this.state.storage.put("team:" + tid, t);
      affected.push(...Object.keys(t.members));
    }
    await this.state.storage.put("devteams:" + newId, tids);
    await this.state.storage.delete("devteams:" + oldId);
    await this.pushTeamMembers(affected.filter((x) => x !== newId));
  }

  async updateLabel(id, label) {
    label = cleanText(label, 40);
    if (!label) return;
    for (const tid of await this.teamsOf(id)) {
      const t = await this.state.storage.get("team:" + tid);
      if (!t || !t.members[id] || t.members[id].label === label) continue;
      t.members[id].label = label;
      await this.state.storage.put("team:" + tid, t);
      await this.pushTeamMembers(Object.keys(t.members).filter((x) => x !== id));
    }
  }

  async removeMember(t, tid, id) {
    delete t.members[id];
    const tids = (await this.teamsOf(id)).filter((x) => x !== tid);
    if (tids.length) await this.state.storage.put("devteams:" + id, tids);
    else await this.state.storage.delete("devteams:" + id);
  }

  async deleteTeam(t, tid) {
    for (const mid of Object.keys(t.members)) await this.removeMember(t, tid, mid);
    await this.state.storage.delete("code:" + t.code);
    await this.state.storage.delete("team:" + tid);
  }

  async teamOp(ws, att, m) {
    const id = att.id;
    const reply = (err) => { try { ws.send(JSON.stringify({ t: "team-res", req: m.req, err })); } catch {} };
    if (this.limited("tm:" + id, 30, 3600_000)) return reply("Çok fazla takım işlemi. Biraz sonra tekrar dene.");
    const st = this.state.storage;
    const mine = await this.teamsOf(id);
    switch (m.op) {
      case "create": {
        const name = cleanText(m.name, 40);
        if (!name) return reply("Takıma bir ad ver.");
        if (mine.length >= TEAM_MAX_PER_DEVICE) return reply("En fazla " + TEAM_MAX_PER_DEVICE + " takımda olabilirsin.");
        const tid = randomCode(12).toLowerCase();
        let code = randomCode(10);
        while ((await st.get("code:" + code)) !== undefined) code = randomCode(10);
        await st.put("team:" + tid, { name, code, owner: id, created: Date.now(), members: { [id]: { label: cleanText(att.label, 40), joined: Date.now() } } });
        await st.put("code:" + code, tid);
        await st.put("devteams:" + id, [...mine, tid]);
        reply();
        return this.pushTeams(id);
      }
      case "join": {
        const code = typeof m.code === "string" ? m.code.toUpperCase().replace(/[^A-Z0-9]/g, "") : "";
        if (this.limited("tj:" + id, 20, 3600_000)) return reply("Çok fazla deneme. Biraz sonra tekrar dene.");
        const tid = code.length === 10 ? await st.get("code:" + code) : undefined;
        const t = tid && (await st.get("team:" + tid));
        if (!t) return reply("Davet kodu geçersiz.");
        if (t.members[id]) return reply("Zaten bu takımdasın.");
        if (mine.length >= TEAM_MAX_PER_DEVICE) return reply("En fazla " + TEAM_MAX_PER_DEVICE + " takımda olabilirsin.");
        if (Object.keys(t.members).length >= TEAM_MAX_MEMBERS) return reply("Takım dolu.");
        t.members[id] = { label: cleanText(att.label, 40), joined: Date.now() };
        await st.put("team:" + tid, t);
        await st.put("devteams:" + id, [...mine, tid]);
        reply();
        return this.pushTeamMembers(Object.keys(t.members));
      }
      case "leave":
      case "kick":
      case "delete":
      case "code": {
        const tid = typeof m.tid === "string" ? m.tid : "";
        const t = mine.includes(tid) && (await st.get("team:" + tid));
        if (!t || !t.members[id]) return reply("Takım bulunamadı.");
        const members = Object.keys(t.members);
        if (m.op === "leave") {
          if (t.owner === id) {
            // Sahip ayrılırsa takım en eski üyeye geçer; tek kişiyse silinir.
            const rest = Object.entries(t.members).filter(([mid]) => mid !== id).sort((a, b) => a[1].joined - b[1].joined);
            if (!rest.length) { await this.deleteTeam(t, tid); reply(); return this.pushTeams(id); }
            t.owner = rest[0][0];
          }
          await this.removeMember(t, tid, id);
          await st.put("team:" + tid, t);
        } else {
          if (t.owner !== id) return reply("Bunu yalnızca takımın sahibi yapabilir.");
          if (m.op === "kick") {
            if (!validId(m.id) || m.id === id || !t.members[m.id]) return reply("Üye bulunamadı.");
            await this.removeMember(t, tid, m.id);
            await st.put("team:" + tid, t);
          } else if (m.op === "delete") {
            await this.deleteTeam(t, tid);
          } else {
            await st.delete("code:" + t.code);
            let code = randomCode(10);
            while ((await st.get("code:" + code)) !== undefined) code = randomCode(10);
            t.code = code;
            await st.put("code:" + code, tid);
            await st.put("team:" + tid, t);
          }
        }
        reply();
        return this.pushTeamMembers(members);
      }
    }
    return reply("Bilinmeyen işlem.");
  }

  async webSocketMessage(ws, msg) {
    if (typeof msg !== "string" || msg.length > 20000) return;
    let m;
    try { m = JSON.parse(msg); } catch { return; }
    if (!m || typeof m.t !== "string") return;
    const att = ws.deserializeAttachment() || {};
    const cleanIds = (a) => (Array.isArray(a) ? [...new Set(a.filter(validId))].slice(0, 100) : []);
    switch (m.t) {
      case "signal-answer":
      case "url": {
        const resolve = typeof m.req === "string" && this.pending.get(m.req);
        if (resolve) resolve(m);
        return;
      }
      case "team":
        if (typeof m.req === "string" && m.req.length < 40) await this.teamOp(ws, att, m);
        return;
      case "hello":
      case "avail":
      case "watch": {
        const was = !!att.avail;
        if (m.t === "hello") {
          att.avail = !!m.avail;
          att.label = cleanText(m.label, 40);
          att.caps = Array.isArray(m.caps) ? m.caps.filter((c) => typeof c === "string").slice(0, 16) : [];
        }
        if (m.t === "avail") att.avail = !!m.on;
        if (m.t === "hello" || m.t === "watch") att.watch = cleanIds(m.t === "hello" ? m.watch : m.ids);
        att.at = Date.now();
        ws.serializeAttachment(att);
        if (was !== att.avail) this.notify(att.id, att.avail);
        if (m.t !== "avail") this.snapshot(ws, att.watch);
        if (m.t === "hello") {
          await this.saveWake(att.id, m.wk, att.net);
          await this.updateLabel(att.id, att.label);
          const list = await this.teamList(att.id);
          try { ws.send(JSON.stringify({ t: "teams", list })); } catch {}
        }
        return;
      }
    }
  }

  webSocketClose(ws, code) {
    const att = ws.deserializeAttachment() || {};
    try { ws.close(code === 1005 || code === 1006 ? 1000 : code, ""); } catch {}
    // Aynı cihazın yeni bağlantısı yoksa çevrimdışı oldu.
    if (att.avail && att.id && !this.online(att.id, ws)) this.notify(att.id, false);
  }

  webSocketError() {}
}
