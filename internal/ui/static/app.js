// AnvisPanel — the panel's own pages. Everything goes through /ispmgr with a session
// (func=auth), exactly as the billing system and the mobile panel call it.
// Data reaches the page only through textContent: no HTML is ever built from data.
"use strict";

// ---------------------------------------------------------------- tiny DOM helper
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "style") { // through CSSOM: the policy forbids style attributes
      for (const decl of String(v).split(";")) {
        const i = decl.indexOf(":");
        if (i > 0) el.style.setProperty(decl.slice(0, i).trim(), decl.slice(i + 1).trim());
      }
    }
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const kid of kids.flat()) {
    if (kid === undefined || kid === null || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}
const $app = () => document.getElementById("app");

// ---------------------------------------------------------------- API
const S = {
  get id() { return sessionStorage.getItem("anvis.sid") || ""; },
  get user() { return sessionStorage.getItem("anvis.user") || ""; },
  get level() { return +(sessionStorage.getItem("anvis.level") || 0); },
  get acting() { return sessionStorage.getItem("anvis.su") || ""; },
  set(id, user, level) {
    sessionStorage.setItem("anvis.sid", id); sessionStorage.setItem("anvis.user", user);
    sessionStorage.setItem("anvis.level", level); sessionStorage.removeItem("anvis.su");
  },
  setActing(name) { name ? sessionStorage.setItem("anvis.su", name) : sessionStorage.removeItem("anvis.su"); },
  clear() { sessionStorage.clear(); },
  staff() { return this.level >= 30; },
};

class ApiError extends Error {
  constructor(type, object, msg) { super(msg || type); this.type = type; this.object = object; }
}

async function api(fn, params = {}, su) {
  const body = new URLSearchParams({ func: fn, out: "json" });
  if (S.id && fn !== "auth") body.set("auth", S.id);
  if (su) body.set("su", su);
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null) body.set(k, v);
  let res;
  try {
    res = await fetch("/ispmgr", { method: "POST", body, credentials: "omit", cache: "no-store" });
  } catch (e) {
    throw new ApiError("network", "", "Server bilan aloqa yo'q");
  }
  let j;
  try { j = await res.json(); } catch (e) { throw new ApiError("error", "", "Server javobi noto'g'ri (" + res.status + ")"); }
  const doc = j.doc || {};
  if (doc.error) {
    const e = doc.error;
    const err = new ApiError(e.$type, e.$object, (e.msg && e.msg.$) || e.$type);
    if (err.type === "auth" && fn !== "auth") { S.clear(); render(); toast("Sessiya tugadi, qayta kiring", true); }
    throw err;
  }
  return doc;
}
const val = (x) => (x && typeof x === "object" ? (x.$ ?? "") : (x ?? ""));
const orig = (x) => (x && typeof x === "object" && "$orig" in x ? x.$orig : val(x));
const rowsOf = (doc) => (Array.isArray(doc.elem) ? doc.elem : doc.elem ? [doc.elem] : []);
const slist = (doc, name) => {
  const l = (doc.slist || []).find((s) => s.$name === name);
  return l ? (l.val || []).map((o) => ({ key: o.$key, label: o.$ })) : [];
};

// ---------------------------------------------------------------- feedback
function toast(msg, bad) {
  let box = document.querySelector(".toasts");
  if (!box) { box = h("div", { class: "toasts" }); document.body.append(box); }
  const t = h("div", { class: "toast" + (bad ? " bad" : "") }, msg);
  box.append(t);
  setTimeout(() => t.remove(), bad ? 6000 : 3500);
}
const errText = (e) => (e instanceof ApiError ? e.message : String(e));

function drawer(title, fields, submitLabel, onSubmit) {
  const err = h("div", { class: "err" });
  const form = h("form", { class: "body", id: "drawer-form" }, fields, err);
  const btn = h("button", { class: "btn primary", type: "submit", form: "drawer-form" }, submitLabel);
  const close = () => { veil.remove(); panel.remove(); document.removeEventListener("keydown", esc); };
  const esc = (e) => { if (e.key === "Escape") close(); };
  const veil = h("div", { class: "veil", onclick: close });
  const panel = h("aside", { class: "drawer", role: "dialog", "aria-label": title },
    h("header", {}, h("h2", {}, title), h("button", { class: "btn ghost", type: "button", onclick: close, "aria-label": "Yopish" }, "✕")),
    form,
    h("footer", {}, h("button", { class: "btn", type: "button", onclick: close }, "Bekor qilish"), btn));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    err.textContent = ""; btn.disabled = true;
    try { await onSubmit(new FormData(form)); close(); }
    catch (x) { err.textContent = errText(x); }
    finally { btn.disabled = false; }
  });
  document.addEventListener("keydown", esc);
  document.body.append(veil, panel);
  const first = form.querySelector("input,select,textarea");
  if (first) first.focus();
}
const input = (label, name, attrs = {}) =>
  h("label", { class: "field" }, h("span", {}, label), h("input", { name, autocomplete: "off", ...attrs }));
const textarea = (label, name, attrs = {}) =>
  h("label", { class: "field" }, h("span", {}, label), h("textarea", { name, spellcheck: "false", ...attrs }));
const select = (label, name, options, selected) =>
  h("label", { class: "field" }, h("span", {}, label),
    h("select", { name }, options.map((o) => h("option", { value: o.key, selected: o.key === selected }, o.label))));
const check = (label, name, on) =>
  h("label", { class: "check" }, h("input", { type: "checkbox", name, checked: on }), label);

function confirmBox(text) { return window.confirm(text); }

// ---------------------------------------------------------------- sign-in
function loginView() {
  const err = h("div", { class: "err" });
  const btn = h("button", { class: "btn primary wide", type: "submit" }, "Kirish");
  const form = h("form", { class: "login-card" },
    h("div", { class: "brand" }, h("img", { src: "/logo.svg", alt: "" }),
      h("div", {}, "AnvisPanel", h("small", {}, "xosting.net hosting paneli"))),
    h("h1", {}, "Hisobingizga kiring"),
    input("Login", "username", { autocomplete: "username", required: true, autofocus: true }),
    input("Parol", "password", { type: "password", autocomplete: "current-password", required: true }),
    err, btn);
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    btn.disabled = true; err.textContent = "";
    const fd = new FormData(form);
    try {
      const d = await api("auth", { username: fd.get("username"), password: fd.get("password") });
      S.set(val(d.auth), val(d.user), val(d.level));
      location.hash = "#/";
      render();
    } catch (x) {
      err.textContent = x.type === "auth" ? "Login yoki parol noto'g'ri" : errText(x);
    } finally { btn.disabled = false; }
  });
  return h("div", { class: "login" }, form);
}

// ---------------------------------------------------------------- shell
const NAV = [
  { group: "Umumiy", items: [
    { id: "", label: "Bosh sahifa", icon: "◎", color: "#4f46e5" },
  ]},
  { group: "Boshqaruv", staff: true, items: [
    { id: "users", label: "Foydalanuvchilar", icon: "👤", color: "#7c3aed" },
    { id: "presets", label: "Tarif shablonlari", icon: "▤", color: "#db2777" },
  ]},
  { group: "Hosting", items: [
    { id: "sites", label: "Saytlar", icon: "◈", color: "#0891b2" },
    { id: "ssl", label: "SSL sertifikatlar", icon: "🔒", color: "#059669" },
  ]},
  { group: "Keyingi bosqichlar", items: [
    { id: "mail", label: "Pochta", icon: "✉", color: "#d97706", soon: "5-kun" },
    { id: "db", label: "Ma'lumotlar bazalari", icon: "⛁", color: "#0ea5e9", soon: "5-kun" },
    { id: "dns", label: "DNS", icon: "⌘", color: "#64748b", soon: "5-kun" },
    { id: "ftp", label: "FTP", icon: "⇅", color: "#a855f7", soon: "5-kun" },
  ]},
];

function route() { return (location.hash.replace(/^#\/?/, "").split("?")[0] || ""); }

function shell(view) {
  const r = route();
  const navs = NAV.filter((g) => !g.staff || (S.staff() && !S.acting)).map((g) =>
    h("div", { class: "nav-group" }, h("div", { class: "nav-title" }, g.group),
      h("nav", { class: "nav" }, g.items.map((it) =>
        h("a", { href: "#/" + it.id, class: r === it.id ? "on" : "" },
          h("i", { style: "background:" + it.color }, it.icon), it.label,
          it.soon ? h("span", { class: "soon" }, it.soon) : null)))));
  const dark = document.documentElement.classList.contains("dark");
  const top = h("div", { class: "top" },
    h("div", { class: "crumbs" }, view.title), h("div", { class: "grow" }),
    S.acting ? h("div", { class: "acting" }, "Siz ", h("b", {}, S.acting), " nomidan ishlayapsiz",
      h("button", { class: "btn", onclick: () => { S.setActing(""); location.hash = "#/users"; render(); } }, "Chiqish")) : null,
    h("div", { class: "who" }, S.staff() ? "Administrator" : "Mijoz", h("b", {}, S.user)),
    h("button", { class: "btn ghost", title: "Mavzu", "aria-label": "Mavzu", onclick: () => {
      document.documentElement.classList.toggle("dark");
      localStorage.setItem("anvis.theme", document.documentElement.classList.contains("dark") ? "dark" : "light");
      render();
    } }, dark ? "☀" : "☾"),
    h("button", { class: "btn", onclick: async () => { try { await api("logout"); } catch (e) {} S.clear(); location.hash = ""; render(); } }, "Chiqish"));
  const content = h("div", { class: "content" });
  const page = h("div", { class: "shell" },
    h("aside", { class: "side" }, h("div", { class: "brand" }, h("img", { src: "/logo.svg", alt: "" }), "AnvisPanel"), navs),
    h("main", { class: "main" }, top, content));
  view.render(content).catch((e) => content.append(h("div", { class: "note" }, errText(e))));
  return page;
}

// ---------------------------------------------------------------- lists
function listBox({ columns, rows, actions, empty, onOpen }) {
  let selected = null;
  const search = h("input", { class: "search", placeholder: "Qidirish…", type: "search" });
  const buttons = actions.map((a) => {
    const b = h("button", { class: "btn" + (a.primary ? " primary" : "") + (a.danger ? " danger" : ""),
      onclick: () => a.run(selected) }, a.label);
    b._needs = a.needs;
    return b;
  });
  const sync = () => buttons.forEach((b) => { if (b._needs) b.disabled = !selected || !b._needs(selected); });
  const tbody = h("tbody");
  const fill = () => {
    tbody.replaceChildren();
    const q = search.value.trim().toLowerCase();
    const shown = rows.filter((r) => !q || columns.some((c) => String(c.text ? c.text(r) : val(r[c.key])).toLowerCase().includes(q)));
    if (!shown.length) {
      tbody.append(h("tr", {}, h("td", { colspan: columns.length, class: "empty" }, empty || "Hech narsa yo'q")));
      return;
    }
    shown.forEach((r, i) => {
      const tr = h("tr", { style: "animation-delay:" + Math.min(i * 18, 300) + "ms" },
        columns.map((c) => h("td", { class: c.mono ? "mono" : "" }, c.cell ? c.cell(r) : (c.text ? c.text(r) : val(r[c.key])))));
      tr.addEventListener("click", () => {
        tbody.querySelectorAll("tr.sel").forEach((x) => x.classList.remove("sel"));
        tr.classList.add("sel"); selected = r; sync();
      });
      if (onOpen) tr.addEventListener("dblclick", () => onOpen(r));
      tbody.append(tr);
    });
  };
  search.addEventListener("input", fill);
  fill(); sync();
  return h("div", { class: "box" },
    h("div", { class: "toolbar" }, buttons, h("div", { class: "grow" }), search),
    h("div", { class: "scroll" }, h("table", {}, h("thead", {}, h("tr", {}, columns.map((c) => h("th", {}, c.label)))), tbody)));
}
const tag = (cls, text, pulse) => h("span", { class: "tag " + cls + (pulse ? " pulse" : "") }, h("span", { class: "dot", style: "background:currentColor" }), text);
const activeTag = (r) => (val(r.active) === "on" ? tag("green", "Faol") : tag("red", "To'xtatilgan"));

async function act(label, fn) {
  try { await fn(); toast(label); render(); } catch (e) { toast(errText(e), true); }
}

// ---------------------------------------------------------------- views
const views = {};

views[""] = { title: "Bosh sahifa", async render(el) {
  const cards = h("div", { class: "cards" });
  el.append(cards);
  const card = (k, v, color, pct) => h("div", { class: "card" }, h("div", { class: "k" }, k), h("div", { class: "v" }, v),
    h("div", { class: "bar" }, h("b", { style: `width:${Math.max(4, Math.min(100, pct))}%;background:${color}` })));
  if (S.staff() && !S.acting) {
    const [users, sites] = await Promise.all([api("user"), api("webdomain")]);
    const u = rowsOf(users), s = rowsOf(sites);
    const active = u.filter((r) => val(r.active) === "on").length;
    cards.append(card("Foydalanuvchilar", u.length, "#7c3aed", 100), card("Faol", active, "#059669", u.length ? active / u.length * 100 : 0),
      card("Saytlar", s.length, "#0891b2", 100), card("HTTPS bilan", s.filter((r) => val(r.secure) === "on").length, "#4f46e5",
        s.length ? s.filter((r) => val(r.secure) === "on").length / s.length * 100 : 0));
  } else {
    const su = S.acting || undefined;
    const [sites, certs] = await Promise.all([api("webdomain", {}, su), api("sslcert", {}, su)]);
    const s = rowsOf(sites), c = rowsOf(certs);
    cards.append(card("Saytlar", s.length, "#0891b2", 100),
      card("HTTPS bilan", s.filter((r) => val(r.secure) === "on").length, "#059669", s.length ? s.filter((r) => val(r.secure) === "on").length / s.length * 100 : 0),
      card("Sertifikatlar", c.length, "#4f46e5", 100));
  }
  const steps = [
    ["1-kun", "Poydevor", "Arxitektura, /ispmgr protokoli (ISPmanager bilan mos), CI."],
    ["2-kun", "Ma'lumotlar bazasi", "SQLite store, ISPmanager'dan import, o'qish funksiyalari."],
    ["3-kun", "Akkauntlar", "Rust agent, foydalanuvchi yaratish/parol/tarif/to'xtatish/o'chirish, kvotalar."],
    ["4-kun", "Saytlar va SSL", "nginx+Apache konfiguratsiyasi, saytlar, Let's Encrypt, sertifikat yuklash."],
  ];
  el.append(h("h3", { style: "margin:4px 0 12px" }, "Bajarilgan ishlar"),
    h("div", { class: "steps" }, steps.map(([d, t, p], i) => h("div", { class: "step", style: "animation-delay:" + i * 60 + "ms" },
      h("h3", {}, tag("green", d), t), h("p", {}, p)))),
    h("div", { class: "note" }, h("b", {}, "Sinov muhiti. "),
      "Bu panel alohida izolyatsiyalangan serverda ishlaydi: bu yerda qilingan amallar haqiqiy mijozlar va jonli serverga tegmaydi. ",
      "Let's Encrypt o'rniga uning test markazi (Pebble) ishlatiladi."));
} };

// users (staff)
views.users = { title: "Foydalanuvchilar", async render(el) {
  const [doc, presets] = await Promise.all([api("user"), api("preset")]);
  const presetOpts = rowsOf(presets).map((p) => ({ key: val(p.name), label: val(p.name) }));
  const rows = rowsOf(doc);
  const disk = (r) => (val(r.quota_total) ? `${val(r.quota_used) || 0} / ${val(r.quota_total) === "0" ? "∞" : val(r.quota_total)} MB` : "—");
  el.append(listBox({
    rows, empty: "Hali foydalanuvchi yo'q",
    columns: [
      { label: "Login", key: "name" },
      { label: "Holat", cell: activeTag },
      { label: "Tarif", text: (r) => val(r.preset) },
      { label: "Egasi", text: (r) => val(r.owner) },
      { label: "Disk", text: disk },
      { label: "Saytlar limiti", text: (r) => val(r.limit_webdomains) || "∞" },
    ],
    onOpen: (r) => { S.setActing(val(r.name)); location.hash = "#/sites"; render(); },
    actions: [
      { label: "+ Yangi foydalanuvchi", primary: true, run: () => drawer("Yangi foydalanuvchi", [
          input("Login", "name", { required: true, pattern: "[a-z][a-z0-9_]{1,15}", placeholder: "masalan: demo2" }),
          h("div", { class: "hint" }, "Kichik lotin harflari va raqamlar, 2–16 belgi."),
          input("Parol", "passwd", { type: "password", required: true, minlength: 8, autocomplete: "new-password" }),
          select("Tarif", "preset", presetOpts, presetOpts[0] && presetOpts[0].key),
        ], "Yaratish", async (fd) => {
          await api("user.edit", { sok: "ok", name: fd.get("name"), passwd: fd.get("passwd"), preset: fd.get("preset") });
          toast("Foydalanuvchi yaratildi: " + fd.get("name")); render();
        }) },
      { label: "Kirish", needs: () => true, run: (r) => { S.setActing(val(r.name)); location.hash = "#/sites"; render(); } },
      { label: "Parol", needs: () => true, run: (r) => drawer("Parolni o'zgartirish: " + val(r.name), [
          input("Yangi parol", "passwd", { type: "password", required: true, minlength: 8, autocomplete: "new-password" }),
        ], "Saqlash", async (fd) => {
          await api("user.edit", { sok: "ok", elid: val(r.name), passwd: fd.get("passwd") });
          toast("Parol o'zgartirildi");
        }) },
      { label: "Tarif", needs: () => true, run: (r) => drawer("Tarifni o'zgartirish: " + val(r.name), [
          select("Tarif", "preset", presetOpts, orig(r.preset)),
        ], "Saqlash", async (fd) => {
          await api("user.edit", { sok: "ok", elid: val(r.name), preset: fd.get("preset") });
          toast("Tarif o'zgartirildi"); render();
        }) },
      { label: "To'xtatish", needs: (r) => val(r.active) === "on", run: (r) => act("To'xtatildi", () => api("user.suspend", { elid: val(r.name) })) },
      { label: "Yoqish", needs: (r) => val(r.active) !== "on", run: (r) => act("Yoqildi", () => api("user.resume", { elid: val(r.name) })) },
      { label: "O'chirish", danger: true, needs: () => true, run: (r) => {
          if (confirmBox(`${val(r.name)} va uning barcha saytlari o'chirilsinmi?`)) act("O'chirildi", () => api("user.delete", { elid: val(r.name) }));
        } },
    ],
  }));
} };

views.presets = { title: "Tarif shablonlari", async render(el) {
  const doc = await api("preset");
  el.append(listBox({
    rows: rowsOf(doc),
    columns: [{ label: "Nomi", key: "name" }, { label: "Daraja", text: (r) => (val(r.level) === "16" ? "Foydalanuvchi" : val(r.level)) }],
    onOpen: (r) => showPreset(val(r.name)),
    actions: [{ label: "Ko'rish", needs: () => true, run: (r) => showPreset(val(r.name)) }],
  }));
} };
async function showPreset(name) {
  const d = await api("preset.edit", { elid: name });
  const labels = { limit_quota: "Disk (MB)", limit_webdomains: "Saytlar", limit_db: "Bazalar", limit_emails: "Pochta qutilari",
    limit_ftp_users: "FTP", limit_cl_cpu: "CPU (%)", limit_cl_pmem: "RAM (MB)", limit_cl_nproc: "Jarayonlar", limit_shell: "SSH" };
  const fields = Object.keys(labels).filter((k) => k in d).map((k) =>
    input(labels[k], k, { value: val(d[k]) || "∞", readonly: true }));
  drawer("Shablon: " + name, [...fields, h("div", { class: "hint" }, "Shablonlarni tahrirlash keyingi bosqichda.")], "Yopish", async () => {});
}

// sites
views.sites = { title: "Saytlar", async render(el) {
  const su = S.acting || undefined;
  const doc = await api("webdomain", {}, su);
  const rows = rowsOf(doc);
  const owner = (r) => su || val(r.owner);
  const staffAll = S.staff() && !S.acting;
  const sslCell = (r) => {
    if (val(r.secure) !== "on") return tag("gray", "HTTP");
    if (val(r.ssl_status_le_issued_error)) return tag("red", "SSL xato");
    return tag("green", "HTTPS");
  };
  el.append(listBox({
    rows, empty: staffAll ? "Saytlar yo'q" : "Hali sayt yo'q — «+ Yangi sayt» tugmasini bosing",
    columns: [
      { label: "Domen", key: "name" },
      ...(staffAll ? [{ label: "Egasi", text: (r) => val(r.owner) }] : []),
      { label: "Holat", cell: activeTag },
      { label: "SSL", cell: sslCell },
      { label: "PHP", text: (r) => (val(r.php) === "on" ? val(r.php_version) || "ha" : "—") },
      { label: "Papka", key: "docroot", mono: true },
    ],
    onOpen: (r) => editSite(owner(r), val(r.name)),
    actions: [
      ...(staffAll ? [] : [{ label: "+ Yangi sayt", primary: true, run: () => newSite(su) }]),
      { label: "Sozlash", needs: () => true, run: (r) => editSite(owner(r), val(r.name)) },
      { label: "Let's Encrypt", needs: () => true, run: (r) => orderCert(owner(r), val(r.name)) },
      { label: "To'xtatish", needs: (r) => val(r.active) === "on", run: (r) => act("Sayt to'xtatildi", () => api("webdomain.suspend", { elid: val(r.name) }, owner(r))) },
      { label: "Yoqish", needs: (r) => val(r.active) !== "on", run: (r) => act("Sayt yoqildi", () => api("webdomain.resume", { elid: val(r.name) }, owner(r))) },
      { label: "O'chirish", danger: true, needs: () => true, run: (r) => {
          if (confirmBox(`${val(r.name)} sayti o'chirilsinmi? (fayllar saqlanib qoladi)`)) act("Sayt o'chirildi", () => api("webdomain.delete", { elid: val(r.name) }, owner(r)));
        } },
    ],
  }));
  if (staffAll) el.append(h("div", { class: "note" }, "Yangi sayt yaratish uchun foydalanuvchiga kiring (Foydalanuvchilar → Kirish)."));
} };

async function newSite(su) {
  const form = await api("webdomain.edit", {}, su);
  const php = slist(form, "php_lsapi_version");
  drawer("Yangi sayt", [
    input("Domen", "name", { required: true, placeholder: "masalan: mening-saytim.uz" }),
    input("Qo'shimcha nomlar (alias)", "aliases", { placeholder: "bo'sh qolsa: www.<domen>" }),
    php.length ? select("PHP versiyasi", "php_lsapi_version", php, php[php.length - 1].key) : null,
    check("HTTPS (vaqtinchalik o'z-o'zidan imzolangan sertifikat bilan)", "secure", true),
  ], "Yaratish", async (fd) => {
    const p = { sok: "ok", name: fd.get("name"), php: "on", php_mode: "php_mode_lsapi" };
    if (fd.get("aliases")) p.aliases = fd.get("aliases");
    if (fd.get("php_lsapi_version")) p.php_lsapi_version = fd.get("php_lsapi_version");
    if (fd.get("secure")) { p.secure = "on"; p.ssl_cert = "selfsigned"; }
    await api("webdomain.edit", p, su);
    toast("Sayt yaratildi: " + fd.get("name")); render();
  });
}

async function editSite(su, name) {
  const d = await api("webdomain.edit", { elid: name }, su);
  const php = slist(d, "php_lsapi_version");
  const certs = slist(d, "ssl_cert").filter((o) => !["selfsigned", "letsencrypt", "ssl_not_used"].includes(o.key));
  drawer("Sayt: " + name, [
    input("Hujjatlar papkasi", "docroot", { value: val(d.docroot), readonly: true }),
    input("Alias'lar", "aliases", { value: val(d.aliases) }),
    php.length ? select("PHP versiyasi", "php_lsapi_version", php, val(d.php_lsapi_version)) : null,
    check("HTTPS", "secure", val(d.secure) === "on"),
    certs.length ? select("SSL sertifikat", "ssl_cert", certs, val(d.ssl_cert)) : null,
    check("HTTP → HTTPS yo'naltirish", "redirect_http", val(d.redirect_http) === "on"),
    check("HSTS", "hsts", val(d.hsts) === "on"),
    check("Gzip siqish", "srv_gzip", val(d.srv_gzip) === "on"),
  ], "Saqlash", async (fd) => {
    const p = { sok: "ok", elid: name, aliases: fd.get("aliases") || "",
      secure: fd.get("secure") ? "on" : "off", redirect_http: fd.get("redirect_http") ? "on" : "off",
      hsts: fd.get("hsts") ? "on" : "off", srv_gzip: fd.get("srv_gzip") ? "on" : "off" };
    if (fd.get("php_lsapi_version")) p.php_lsapi_version = fd.get("php_lsapi_version");
    if (fd.get("secure") && fd.get("ssl_cert")) p.ssl_cert = fd.get("ssl_cert");
    await api("webdomain.edit", p, su);
    toast("Saqlandi"); render();
  });
}

async function orderCert(su, site) {
  const f = await api("letsencrypt.generate", { domain_name: site }, su);
  const names = val(f.domain).split(/\s+/).filter(Boolean);
  drawer("Let's Encrypt: " + site, [
    input("Sertifikat nomi", "crtname", { value: val(f.crtname), required: true }),
    h("div", { class: "field" }, h("span", {}, "Nomlar"), ...names.map((n) => check(n, "n:" + n, true))),
    input("Email", "email", { value: val(f.email), type: "email" }),
    check("Tayyor bo'lgach saytga o'rnatish", "enable_cert", true),
    h("div", { class: "hint" }, "Buyurtma orqa fonda bajariladi; holatini «SSL sertifikatlar» bo'limida ko'rasiz."),
  ], "Buyurtma berish", async (fd) => {
    const chosen = names.filter((n) => fd.get("n:" + n));
    await api("letsencrypt.generate", { sok: "ok", domain_name: site, crtname: fd.get("crtname"), domain: chosen.join(" "),
      email: fd.get("email"), domain_type: "web", enable_cert: fd.get("enable_cert") ? "on" : "off", keylen: "2048" }, su);
    toast("Buyurtma qabul qilindi"); location.hash = "#/ssl"; render();
  });
}

// certificates
let sslTimer = 0;
views.ssl = { title: "SSL sertifikatlar", async render(el) {
  clearTimeout(sslTimer);
  const su = S.acting || undefined;
  if (S.staff() && !S.acting) {
    el.append(h("div", { class: "note" }, "Sertifikatlar har bir foydalanuvchiga tegishli: Foydalanuvchilar → Kirish."));
    return;
  }
  const doc = await api("sslcert", {}, su);
  const rows = rowsOf(doc);
  const state = (r) => {
    if (val(r.letsencrypt_processing) === "on" || val(r.letsencrypt_verifying) === "on")
      return val(r.letsencrypt_has_error) === "on" ? tag("amber", "Qayta urinmoqda", true) : tag("blue", "Berilmoqda…", true);
    if (val(r.letsencrypt_failed) === "on") return tag("red", "Berilmadi");
    if (orig(r.type) === "ssl_existing") return tag("green", "Amalda");
    return tag("gray", "O'z-o'zidan imzolangan");
  };
  el.append(listBox({
    rows, empty: "Sertifikat yo'q",
    columns: [
      { label: "Nomi", key: "key" },
      { label: "Holat", cell: state },
      { label: "Turi", text: (r) => (val(r.is_letsencrypt) === "on" ? "Let's Encrypt" : orig(r.type) === "ssl_existing" ? "Yuklangan" : "Vaqtinchalik") },
      { label: "Nomlar", key: "info" },
      { label: "Amal qiladi", key: "valid_after" },
      { label: "Saytlar", key: "webdomains" },
    ],
    actions: [
      { label: "+ Sertifikat yuklash", primary: true, run: () => uploadCert(su) },
      { label: "O'chirish", danger: true, needs: () => true, run: (r) => {
          if (confirmBox(val(r.key) + " sertifikati o'chirilsinmi?")) act("O'chirildi", () => api("sslcert.delete", { elid: val(r.key) }, su));
        } },
    ],
  }));
  el.append(h("div", { class: "note" }, "Let's Encrypt buyurtmasi: Saytlar → saytni tanlang → «Let's Encrypt»."));
  if (rows.some((r) => val(r.letsencrypt_processing) === "on")) {
    sslTimer = setTimeout(() => { if (route() === "ssl") render(); }, 4000);
  }
} };

function uploadCert(su) {
  drawer("Sertifikat yuklash", [
    input("Nomi", "crtname", { required: true, pattern: "[A-Za-z0-9._-]+", placeholder: "masalan: mysite_2027" }),
    textarea("Sertifikat (PEM)", "crt", { required: true, placeholder: "-----BEGIN CERTIFICATE-----" }),
    textarea("Maxfiy kalit (PEM)", "key", { required: true, placeholder: "-----BEGIN PRIVATE KEY-----" }),
    textarea("Zanjir (ixtiyoriy)", "cacrt", {}),
  ], "Yuklash", async (fd) => {
    await api("sslcert.setcrt", { sok: "ok", crtname: fd.get("crtname"), crt: fd.get("crt"), key: fd.get("key"), cacrt: fd.get("cacrt") }, su);
    toast("Sertifikat yuklandi"); render();
  });
}

// read-only lists of what comes next
function soonView(title, fn, columns) {
  return { title, async render(el) {
    el.append(h("div", { class: "note", style: "margin:0 0 14px" }, h("b", {}, "5-kunda. "),
      "Hozir faqat ko'rish mumkin: ro'yxat ISPmanager'dan import qilingan ma'lumotdan o'qiladi, yaratish/o'zgartirish keyingi bosqichda."));
    if (S.staff() && !S.acting) { el.append(h("div", { class: "note" }, "Foydalanuvchiga kiring (Foydalanuvchilar → Kirish).")); return; }
    const doc = await api(fn, {}, S.acting || undefined);
    el.append(listBox({ rows: rowsOf(doc), columns, actions: [], empty: "Hali yo'q" }));
  } };
}
views.mail = soonView("Pochta", "emaildomain", [{ label: "Domen", key: "name" }, { label: "Holat", cell: activeTag }]);
views.db = soonView("Ma'lumotlar bazalari", "db", [{ label: "Nomi", key: "name" }, { label: "Server", key: "server" }]);
views.dns = soonView("DNS", "domain", [{ label: "Zona", key: "name" }]);
views.ftp = soonView("FTP", "ftp.user", [{ label: "Login", key: "name" }, { label: "Papka", key: "home", mono: true }]);

// ---------------------------------------------------------------- render
function render() {
  const app = $app();
  if (!S.id) { app.replaceChildren(loginView()); return; }
  let r = route();
  if (!views[r] || ((r === "users" || r === "presets") && (!S.staff() || S.acting))) r = "";
  app.replaceChildren(shell(views[r]));
}
if (localStorage.getItem("anvis.theme") === "dark") document.documentElement.classList.add("dark");
// A one-time sign-in link (the billing system's "open the panel") arrives as
// #key=…&username=…: the fragment never reaches a server. It is removed from the
// address at once and the key is spent for a session.
async function keySignIn() {
  const p = new URLSearchParams(location.hash.slice(1));
  const user = p.get("username"), key = p.get("key");
  if (!user || !key) return;
  history.replaceState(null, "", location.pathname + location.search);
  try {
    const d = await api("auth", { username: user, key });
    S.set(val(d.auth), val(d.user), val(d.level));
  } catch (e) {
    toast("Kirish havolasi eskirgan yoki allaqachon ishlatilgan", true);
  }
}
window.addEventListener("hashchange", render);
document.addEventListener("DOMContentLoaded", async () => { await keySignIn(); render(); });
