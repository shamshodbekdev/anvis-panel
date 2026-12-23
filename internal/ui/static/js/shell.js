// The frame around every page: the navigation tree, the top bar, the "acting for"
// banner, and the router that picks the page from the address (#/sites).
import { h, icon } from "./dom.js";
import { api, session, errText } from "./api.js";
import { skeleton } from "./ui.js";
import { brand, loadPublicBrand } from "./brand.js";
import { t, LANGS, lang, setLang } from "./i18n.js";
import { palette, paletteKeys, langItems } from "./palette.js";

/** pages register here: id → {title, icon, group, when(), render(el, ctx)} */
export const pages = new Map();
export function page(id, def) { pages.set(id, { id, ...def }); }

const GROUPS = [
  { id: "main", label: "Umumiy" },
  { id: "manage", label: "Boshqaruv" },
  { id: "hosting", label: "Hosting" },
  { id: "services", label: "Xizmatlar" },
  { id: "account", label: "Hisob" },
];

/** what each page is for, under its title (the dashboard and the setup page say it themselves) */
const DESC = {
  users: "Hosting hisoblari: yaratish, tarifini o'zgartirish, to'xtatish va ular nomidan ishlash",
  presets: "Tariflar: disk, saytlar, pochta, bazalar va CPU/RAM limitlari",
  resellers: "O'z mijozlariga hosting sotadigan hamkorlar va ularning limitlari",
  branding: "Panel nomi, rangi va logotipi — mijozlar shuni ko'radi",
  journal: "Panelda kim, qachon, nima qilgani va natijasi",
  sites: "Domenlar, ularning papkasi, PHP versiyasi va HTTPS",
  ssl: "Saytlar sertifikatlari: bepul Let's Encrypt yoki o'zingizniki",
  resources: "Har bir hisob ishlatayotgan protsessor, xotira va jarayonlar",
  mail: "Pochta qutilari, yo'naltirishlar va pochta domenlari",
  db: "MySQL va PostgreSQL bazalari va ularning foydalanuvchilari",
  dns: "Domenlaringizning DNS yozuvlari: A, CNAME, MX, TXT …",
  ftp: "Fayllarni FTP orqali yuklash uchun hisoblar",
  cron: "Belgilangan vaqtda o'zi ishlaydigan buyruqlar",
  apps: "Python va Node.js ilovalari, Telegram botlar, SSH va Redis",
  files: "Hosting fayllari: yuklash, tahrirlash, arxivlash, huquqlar",
  profile: "Parol, ikki bosqichli kirish va hisobingiz ma'lumotlari",
};

/** pages opened lately (the palette offers them first) */
const RECENT = "anvis.recent";
const recent = () => { try { return JSON.parse(localStorage.getItem(RECENT) || "[]"); } catch (e) { return []; } };
function remember(id) {
  if (!id || id === "login") return;
  localStorage.setItem(RECENT, JSON.stringify([id, ...recent().filter((x) => x !== id)].slice(0, 5)));
}

export function route() {
  const [path, query] = location.hash.replace(/^#\/?/, "").split("?");
  return { id: path || "", params: new URLSearchParams(query || "") };
}
export function go(id, params) {
  const q = params ? "?" + new URLSearchParams(params) : "";
  if (location.hash === "#/" + id + q) render(); else location.hash = "#/" + id + q;
}

const collapsed = new Set(JSON.parse(localStorage.getItem("anvis.nav") || "[]"));

function nav(current) {
  return GROUPS.map((g) => {
    const items = [...pages.values()].filter((p) => p.group === g.id && (!p.when || p.when()));
    if (!items.length) return null;
    const open = !collapsed.has(g.id) || items.some((p) => p.id === current);
    const list = h("ul", { class: "nav-items", id: "nav-" + g.id, hidden: !open },
      items.map((p) => h("li", {}, h("a", { href: "#/" + p.id, class: p.id === current ? "on" : "", title: p.title,
        "aria-current": p.id === current ? "page" : false, style: "--c:" + (p.color || "var(--blue)") },
      h("span", { class: "nav-ico" }, icon(p.icon || "list", 17)), h("span", {}, p.title),
      p.badge ? h("span", { class: "badge" }, p.badge) : null))));
    const btn = h("button", { class: "nav-title", type: "button", "aria-expanded": String(open), "aria-controls": "nav-" + g.id,
      onclick: () => {
        const nowOpen = list.hidden;
        list.hidden = !nowOpen; btn.setAttribute("aria-expanded", String(nowOpen));
        nowOpen ? collapsed.delete(g.id) : collapsed.add(g.id);
        localStorage.setItem("anvis.nav", JSON.stringify([...collapsed]));
      } }, h("span", {}, g.label), icon("chevron", 14));
    return h("div", { class: "nav-group" }, btn, list);
  });
}

function toggleTheme() {
  const dark = document.documentElement.classList.toggle("dark");
  localStorage.setItem("anvis.theme", dark ? "dark" : "light");
  render();
}

async function signOut() {
  try { await api("logout", {}, ""); } catch (e) { /* the session ends here either way */ }
  session.clear(); location.hash = ""; await loadPublicBrand(); render();
}

/** the language list (top bar and sign-in page) */
export function langPicker() {
  const sel = h("select", { class: "lang-pick", "aria-label": "Til" },
    LANGS.map(([k, label]) => h("option", { value: k, selected: k === lang }, label)));
  sel.addEventListener("change", (e) => { setLang(e.target.value); render(); });
  return sel;
}

/** what the palette offers: the pages the person may open, then the panel's own actions */
function commands() {
  if (!session.id) return null;
  const dark = document.documentElement.classList.contains("dark");
  const out = [];
  const open = (p) => !p.when || p.when();
  for (const id of recent()) {
    const p = pages.get(id);
    if (p && open(p) && id !== route().id) out.push({ group: "So'nggi", label: p.title, hint: (GROUPS.find((g) => g.id === p.group) || {}).label, icon: p.icon, color: p.color, run: () => go(p.id) });
  }
  for (const g of GROUPS) {
    for (const p of pages.values()) {
      if (p.group !== g.id || p.id === "login" || (p.when && !p.when())) continue;
      out.push({ group: "Sahifalar", label: p.title, hint: g.label, icon: p.icon, color: p.color, run: () => go(p.id) });
    }
  }
  out.push({ group: "Amallar", label: dark ? "Yorug' mavzu" : "Qorong'i mavzu", icon: dark ? "sun" : "moon", color: "var(--amber)", run: toggleTheme },
    ...langItems((k) => { setLang(k); render(); }),
    { group: "Amallar", label: "Chiqish", icon: "logout", color: "var(--red)", run: signOut });
  return out;
}
paletteKeys(commands);

const isMac = /Mac|iPhone|iPad/.test(navigator.platform || "");
const kbdK = () => h("kbd", {}, isMac ? "⌘K" : "Ctrl K");

function topBar(p, openMenu) {
  const dark = document.documentElement.classList.contains("dark");
  const role = session.admin() ? "Administrator" : session.manager() ? "Reseller" : "Mijoz";
  return h("header", { class: "top" },
    h("button", { class: "icon-btn menu-btn", type: "button", "aria-label": "Menyu", onclick: openMenu }, icon("menu")),
    h("nav", { class: "crumbs", "aria-label": "Siz shu yerdasiz" },
      p.id ? h("a", { class: "crumb-home hide-sm", href: "#/", title: "Bosh sahifa", "aria-label": "Bosh sahifa" }, icon("home", 15)) : null,
      p.id ? h("span", { class: "hide-sm sep" }, "/") : null,
      p.id ? h("span", { class: "muted hide-sm" }, (GROUPS.find((g) => g.id === p.group) || {}).label || "") : null,
      p.id ? h("span", { class: "hide-sm sep" }, "/") : null, h("h1", {}, p.title)),
    h("div", { class: "grow" }),
    h("button", { class: "top-search", type: "button", "aria-label": "Qidirish", title: "Qidirish", onclick: () => palette(commands()) },
      icon("search", 16), h("span", {}, "Qidirish…"), kbdK()),
    h("span", { class: "top-sep" }),
    langPicker(),
    h("button", { class: "icon-btn", type: "button", title: dark ? "Yorug' mavzu" : "Qorong'i mavzu",
      "aria-label": dark ? "Yorug' mavzu" : "Qorong'i mavzu", onclick: toggleTheme }, icon(dark ? "sun" : "moon")),
    h("a", { class: "who", href: "#/profile", title: "Profil va xavfsizlik" },
      h("span", { class: "avatar", "aria-hidden": "true" }, (session.user[0] || "?").toUpperCase()),
      h("span", { class: "hide-sm" }, h("b", {}, session.user), h("small", {}, role))),
    h("button", { class: "icon-btn", type: "button", title: "Chiqish", "aria-label": "Chiqish", onclick: signOut }, icon("logout")));
}

function actingBanner() {
  if (!session.acting) return null;
  return h("div", { class: "acting", role: "status" }, icon("users", 16),
    h("span", {}, "Siz ", h("b", {}, session.acting), " nomidan ishlayapsiz"),
    h("button", { class: "btn small", type: "button", onclick: () => { session.actAs(""); go("users"); } }, "Hisobingizga qaytish"));
}

/** phones: the four pages used most, and the whole menu, at the thumb */
function tabBar(p, openMenu) {
  const want = session.hostingView() ? ["", "sites", "files", "mail"] : ["", "users", "sites", session.admin() ? "journal" : "profile"];
  const items = want.map((id) => pages.get(id)).filter((x) => x && (!x.when || x.when()));
  return h("nav", { class: "tabbar", "aria-label": "Tezkor o'tish" },
    items.map((x) => h("a", { href: "#/" + x.id, class: x.id === p.id ? "on" : "", "aria-current": x.id === p.id ? "page" : false,
      style: "--c:" + (x.color || "var(--blue)") }, icon(x.icon || "list", 20), h("span", {}, x.id ? x.title : "Asosiy"))),
    h("button", { type: "button", onclick: openMenu }, icon("menu", 20), h("span", {}, "Menyu")));
}

let seq = 0;
export function render() {
  const app = document.getElementById("app");
  const r = route();
  if (!session.id) { app.replaceChildren(pages.get("login").render()); return; }
  let p = pages.get(r.id);
  if (!p || p.id === "login" || (p.when && !p.when())) p = pages.get("");
  document.title = t(p.title) + " · " + brand.name;
  const content = h("div", { class: "content", id: "main", tabindex: "-1" }, skeleton());
  const rail = localStorage.getItem("anvis.rail") === "1";
  const side = h("aside", { class: "side", "aria-label": "Bo'limlar" },
    h("div", { class: "side-head" },
      h("a", { class: "brand", href: "#/", title: brand.name }, h("img", { src: brand.logo, alt: "" }), h("span", {}, brand.name))),
    h("button", { class: "side-search", type: "button", title: "Qidirish", onclick: () => palette(commands()) },
      icon("search", 16), h("span", {}, "Qidirish…"), kbdK()),
    h("nav", {}, nav(p.id)),
    h("div", { class: "side-foot" },
      h("button", { class: "rail-btn", type: "button", title: rail ? "Menyuni yoyish" : "Menyuni yig'ish", "aria-pressed": String(rail),
        onclick: () => { localStorage.setItem("anvis.rail", rail ? "0" : "1"); render(); } },
      icon("collapse", 17), h("span", {}, rail ? "Menyuni yoyish" : "Menyuni yig'ish"))));
  const shell = h("div", { class: "shell" + (rail ? " rail" : "") },
    h("a", { class: "skip", href: "#main", onclick: (e) => { e.preventDefault(); content.focus(); } }, "Asosiy qismga o'tish"),
    side, h("div", { class: "veil side-veil", onclick: () => shell.classList.remove("menu-open") }),
    h("main", { class: "main" }, topBar(p, () => shell.classList.add("menu-open")), actingBanner(), content),
    tabBar(p, () => shell.classList.add("menu-open")));
  side.addEventListener("click", (e) => { if (e.target.closest("a")) shell.classList.remove("menu-open"); });
  app.replaceChildren(shell);
  const mine = ++seq;
  const ctx = { params: r.params, redraw: render, stale: () => mine !== seq };
  const body = h("div", { class: "page" });
  remember(p.id);
  if (DESC[p.id]) {
    body.append(h("div", { class: "page-head", style: "--c:" + (p.color || "var(--blue)") },
      h("span", { class: "page-ico" }, icon(p.icon || "list", 22)),
      h("div", {}, h("h2", {}, p.title), h("p", {}, DESC[p.id]))));
  }
  Promise.resolve(p.render(body, ctx)).then(() => {
    if (mine !== seq) return;
    // a list titled as the page needs no second title under the page's header
    if (DESC[p.id]) body.querySelectorAll(".tb-head>h2").forEach((x) => { if (x.textContent === t(p.title)) x.remove(); });
    content.replaceChildren(body);
  })
    .catch((e) => { if (mine === seq) content.replaceChildren(h("div", { class: "note bad" }, errText(e))); });
}
