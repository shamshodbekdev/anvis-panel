// Databases: MySQL and PostgreSQL databases of the account, their users, and phpMyAdmin (MySQL).
import { h, icon } from "../dom.js";
import { api, session, val, rows, slist } from "../api.js";
import { page } from "../shell.js";
import { list, drawer, confirm, input, select, section, mib, act, toast, empty } from "../ui.js";
import { passwordField } from "../common.js";

const SUFFIX = "[a-z0-9_]{1,32}";
const me = () => session.acting || session.user;

const pairOf = (r) => val(r.pair) || val(r.name) + "->MySQL";
const serverOf = (r) => val(r.server) || "MySQL";

// users: server -> the account's users there
async function newDB(redraw, users) {
  const prefix = me() + "_";
  let servers = ["MySQL"];
  try {
    const keys = slist(await api("db.edit", {}), "server").map((o) => o.key).filter(Boolean);
    if (keys.length) servers = keys;
  } catch { /* MySQL only */ }
  const userSel = select("Foydalanuvchi", "user", [{ key: "*", label: "Yangi foydalanuvchi" }], "*");
  const fillUsers = (srv) => {
    const sel = userSel.querySelector("select");
    sel.replaceChildren(...[{ key: "*", label: "Yangi foydalanuvchi" }, ...(users[srv] || []).map((u) => ({ key: u, label: u }))]
      .map((o) => h("option", { value: o.key }, o.label)));
    sel.value = "*"; newUser.hidden = false;
  };
  const newUser = h("div", {}, input("Yangi foydalanuvchi nomi", "username", { pattern: SUFFIX, placeholder: "wp" }, "Oldiga «" + prefix + "» qo'shiladi."),
    passwordField("Foydalanuvchi paroli", "password", false));
  userSel.querySelector("select").addEventListener("change", (e) => { newUser.hidden = e.target.value !== "*"; });
  const charset = select("Kodlash", "charset", ["utf8mb4", "utf8mb3", "latin1", "cp1251"].map((c) => ({ key: c, label: c })), "utf8mb4");
  const pgNote = h("p", { class: "hint", hidden: true }, "PostgreSQL bazasi UTF-8 kodlashda yaratiladi. Ulanish: host /run/postgresql (yoki 127.0.0.1), port 5432.");
  const srvSel = select("Server", "server", servers.map((x) => ({ key: x, label: x })), servers[0]);
  const onServer = (srv) => { charset.hidden = srv !== "MySQL"; pgNote.hidden = srv !== "PostgreSQL"; fillUsers(srv); };
  srvSel.querySelector("select").addEventListener("change", (e) => onServer(e.target.value));
  const fields = [
    input("Baza nomi", "name", { required: true, pattern: SUFFIX, placeholder: "shop", autocapitalize: "none", spellcheck: "false" },
      "To'liq nomi: " + prefix + "<nom>. Kichik harf, raqam va _."),
  ];
  if (servers.length > 1) fields.push(srvSel);
  fields.push(charset, pgNote, section("Kirish huquqi", userSel, newUser));
  onServer(servers[0]);
  drawer("Yangi ma'lumotlar bazasi", fields, { submit: "Yaratish", onSubmit: async (fd) => {
    const server = fd.get("server") || "MySQL";
    const p = { sok: "ok", name: String(fd.get("name")).trim().toLowerCase(), server, user: fd.get("user") };
    if (server === "MySQL") p.charset = fd.get("charset");
    if (p.user === "*") {
      if (!fd.get("username") || !fd.get("password")) throw new Error("Yangi foydalanuvchi nomi va parolini kiriting");
      Object.assign(p, { username: String(fd.get("username")).trim().toLowerCase(), password: fd.get("password"), confirm: fd.get("password") });
    }
    await api("db.edit", p);
    toast("Baza yaratildi"); redraw();
  } });
}

async function users(r, redraw) {
  const pair = pairOf(r);
  const d = await api("db.users", { elid: pair });
  const names = rows(d).map((u) => val(u.name));
  const box = drawer("Foydalanuvchilar: " + val(r.name), [
    names.length ? h("ul", { class: "plain-list" }, names.map((n) => h("li", { class: "row between" }, h("span", { class: "mono" }, n),
      h("button", { class: "btn small", type: "button", onclick: () => { box.close(); setPassword(pair, n); } }, icon("key", 14), "Parol")))) :
      empty("Foydalanuvchi yo'q"),
    section("Yangi foydalanuvchi qo'shish",
      input("Nomi", "name", { pattern: SUFFIX, placeholder: "reader" }, "Oldiga «" + me() + "_» qo'shiladi."),
      passwordField("Parol", "password", false)),
  ], { submit: "Qo'shish", onSubmit: async (fd) => {
    if (!fd.get("name") || !fd.get("password")) throw new Error("Nom va parolni kiriting");
    await api("db.users.edit", { sok: "ok", plid: pair, name: String(fd.get("name")).trim().toLowerCase(),
      password: fd.get("password"), confirm: fd.get("password") });
    toast("Foydalanuvchi qo'shildi"); redraw();
  } });
}

function setPassword(pair, user) {
  drawer("Parol: " + user, [passwordField("Yangi parol", "password")], { onSubmit: async (fd) => {
    await api("db.users.edit", { sok: "ok", plid: pair, elid: user, password: fd.get("password"), confirm: fd.get("password") });
    toast("Parol o'zgartirildi");
  } });
}

/** phpMyAdmin: the panel makes a short-lived MySQL user for this one sign-in */
async function phpMyAdmin(r) {
  try {
    let sid = session.id;
    if (session.acting) sid = val((await api("su", { elid: session.acting }, "")).auth);
    const res = await fetch("/mancgi/dbadmin?" + new URLSearchParams({ auth: sid, elid: val(r.name) + "->MySQL" }),
      { credentials: "omit", cache: "no-store" });
    if (!res.ok) throw new Error("phpMyAdmin ochilmadi (" + res.status + ")");
    // the answer is a form for phpMyAdmin's sign-in: its values are read, never shown
    const doc = new DOMParser().parseFromString(await res.text(), "text/html");
    const src = doc.querySelector("form#pma");
    if (!src || !src.getAttribute("action")) throw new Error("phpMyAdmin bu serverda sozlanmagan");
    const form = h("form", { method: "post", action: src.getAttribute("action"), target: "_blank", rel: "noopener", hidden: true },
      [...src.querySelectorAll("input")].map((i) => h("input", { type: "hidden", name: i.name, value: i.value })));
    document.body.append(form); form.submit(); form.remove();
  } catch (e) { toast(e.message || String(e), true); }
}

async function render(el, ctx) {
  const doc = await api("db");
  const redraw = ctx.redraw;
  const all = rows(doc);
  const known = {};
  await Promise.all(all.map(async (r) => {
    const set = (known[serverOf(r)] ||= new Set());
    try { rows(await api("db.users", { elid: pairOf(r) })).forEach((u) => set.add(val(u.name))); } catch (e) { /* listed without */ }
  }));
  const knownLists = Object.fromEntries(Object.entries(known).map(([k, v]) => [k, [...v]]));
  el.append(list({ title: "Ma'lumotlar bazalari", rows: all, onOpen: (r) => users(r, redraw),
    emptyState: "Hali baza yo'q — «Yangi baza» tugmasini bosing",
    columns: [
      { label: "Nomi", key: "name", mono: true },
      { label: "Hajmi", text: (r) => val(r.size), cell: (r) => mib(val(r.size)) },
      { label: "Foydalanuvchilar", key: "user_count" },
      { label: "Server", text: (r) => `${serverOf(r)} · localhost`, hideSmall: true },
    ],
    actions: [
      { label: "Yangi baza", icon: "plus", primary: true, run: () => newDB(redraw, knownLists) },
      { label: "Foydalanuvchilar", needs: () => true, run: (r) => users(r, redraw) },
      { label: "phpMyAdmin", icon: "external", needs: (r) => serverOf(r) === "MySQL", run: phpMyAdmin },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Bazani o'chirish", ok: "O'chirish", typed: val(r.name),
          text: `${val(r.name)} bazasi barcha jadvallari bilan butunlay o'chiriladi.` })) {
          act("Baza o'chirildi", () => api("db.delete", { elid: pairOf(r) }), redraw);
        } } },
    ] }));
}

page("db", { title: "Ma'lumotlar bazalari", icon: "db", group: "services", color: "#0ea5e9", when: () => session.hostingView(), render });
