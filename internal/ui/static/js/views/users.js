// Hosting accounts (administrators and resellers): create, plan and limits, password,
// act for the account, suspend, two-factor reset, delete.
import { h, icon } from "../dom.js";
import { api, session, val, rows } from "../api.js";
import { page, go } from "../shell.js";
import { list, drawer, confirm, input, select, check, section, field, activeTag, bar, mib, act, toast, copyText } from "../ui.js";

const CUSTOM = "#custom";
const LIMITS = [
  { key: "limit_quota", label: "Disk (MB)" },
  { key: "limit_webdomains", label: "Saytlar" },
  { key: "limit_db", label: "Ma'lumotlar bazalari" },
  { key: "limit_emails", label: "Pochta qutilari" },
  { key: "limit_ftp_users", label: "FTP foydalanuvchilar" },
  { key: "limit_scheduler", label: "Cron vazifalari" },
  { key: "limit_cl_cpu", label: "CPU (%)" },
  { key: "limit_cl_pmem", label: "RAM (MB)" },
];

/** a strong random password (no look-alike characters) */
export function newPassword(n = 16) {
  const abc = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";
  const r = crypto.getRandomValues(new Uint32Array(n));
  return Array.from(r, (x) => abc[x % abc.length]).join("");
}

function passwordField(label = "Parol") {
  const inp = h("input", { class: "input mono", name: "passwd", type: "password", required: true, minlength: 8,
    autocomplete: "new-password", spellcheck: "false" });
  const show = h("button", { class: "btn small", type: "button", onclick: () => {
    inp.type = inp.type === "password" ? "text" : "password"; show.textContent = inp.type === "password" ? "Ko'rsatish" : "Yashirish";
  } }, "Ko'rsatish");
  const gen = h("button", { class: "btn small", type: "button", onclick: () => {
    inp.value = newPassword(); inp.type = "text"; show.textContent = "Yashirish"; copyText(inp.value, "Parol yaratildi va nusxa olindi");
  } }, icon("key", 14), "Yaratish");
  return field(label, h("div", { class: "row" }, inp, show, gen), "Kamida 8 belgi. «Yaratish» kuchli parol beradi.");
}

/** limit fields; placeholders show what the plan gives, values what is set */
function limitFields(current = {}, planned = {}) {
  const fields = LIMITS.map((l) => input(l.label, l.key, {
    value: current[l.key] ?? "", inputmode: "numeric", pattern: "[0-9]*",
    placeholder: planned[l.key] ? planned[l.key] : "cheklanmagan" }));
  const shell = check("SSH kirish", "limit_shell", (current.limit_shell ?? planned.limit_shell) === "on");
  return h("div", { class: "grid-fields" }, fields, shell);
}

async function presetLimits(name) {
  if (!name || name === CUSTOM) return {};
  const d = await api("preset.edit", { elid: name }, "");
  return Object.fromEntries(LIMITS.map((l) => [l.key, val(d[l.key])]).concat([["limit_shell", val(d.limit_shell)]]));
}

/** the limit_* parameters of a form, only those that differ from before */
function changedLimits(fd, before = {}) {
  const out = {};
  for (const l of LIMITS) {
    const v = String(fd.get(l.key) || "").trim();
    if (v !== String(before[l.key] ?? "")) out[l.key] = v || "0";
  }
  const shell = fd.get("limit_shell") ? "on" : "off";
  if (shell !== (before.limit_shell || "off")) out.limit_shell = shell;
  return out;
}

async function createUser(presets, redraw) {
  const first = presets[0] ? presets[0].key : CUSTOM;
  let planned = await presetLimits(first);
  const box = h("div", {}, limitFields({}, planned));
  const presetSel = select("Tarif", "preset", [...presets, { key: CUSTOM, label: "Maxsus (limitlarni o'zingiz belgilaysiz)" }], first);
  presetSel.querySelector("select").addEventListener("change", async (e) => {
    planned = await presetLimits(e.target.value);
    box.replaceChildren(limitFields({}, planned));
  });
  drawer("Yangi foydalanuvchi", [
    input("Login", "name", { required: true, pattern: "[a-z][a-z0-9_\\-]{0,31}", maxlength: 32, autocapitalize: "none",
      spellcheck: "false", placeholder: "masalan: mijoz1" }, "Kichik lotin harflari, raqamlar, _ va -; harf bilan boshlanadi."),
    passwordField(),
    presetSel,
    h("details", { class: "more" }, h("summary", {}, "Limitlarni o'zgartirish"),
      h("p", { class: "muted" }, "Bo'sh qoldirilsa tarifdagi qiymat olinadi."), box),
  ], { submit: "Yaratish", wide: true, onSubmit: async (fd) => {
    const extra = {};
    for (const l of LIMITS) { const v = String(fd.get(l.key) || "").trim(); if (v) extra[l.key] = v; }
    if (fd.get("preset") === CUSTOM || fd.get("limit_shell") !== (planned.limit_shell === "on" ? "on" : null)) {
      extra.limit_shell = fd.get("limit_shell") ? "on" : "off";
    }
    await api("user.edit", { sok: "ok", name: String(fd.get("name")).trim(), passwd: fd.get("passwd"), preset: fd.get("preset"), ...extra }, "");
    toast("Foydalanuvchi yaratildi: " + fd.get("name"));
    redraw();
  } });
}

async function editUser(name, presets, redraw) {
  const d = await api("user.edit", { elid: name }, "");
  const current = Object.fromEntries(LIMITS.map((l) => [l.key, val(d[l.key])]).concat([["limit_shell", val(d.limit_shell)]]));
  const now = val(d.preset) || CUSTOM;
  const box = h("div", {}, limitFields(current, await presetLimits(now)));
  const presetSel = select("Tarif", "preset", [...presets, { key: CUSTOM, label: "Maxsus" }], now,
    "Boshqa tarifga o'tkazilsa, uning barcha limitlari olinadi.");
  presetSel.querySelector("select").addEventListener("change", async (e) => {
    const p = await presetLimits(e.target.value);
    box.replaceChildren(limitFields(e.target.value === now ? current : p, p));
  });
  drawer("Foydalanuvchi: " + name, [
    h("dl", { class: "facts" },
      h("dt", {}, "Uy papkasi"), h("dd", { class: "mono" }, val(d.home)),
      h("dt", {}, "Yaratilgan"), h("dd", {}, val(d.create_time) || "—"),
      val(d.owner) ? [h("dt", {}, "Reseller"), h("dd", {}, val(d.owner))] : null),
    presetSel,
    section("Limitlar", box),
  ], { submit: "Saqlash", wide: true, onSubmit: async (fd) => {
    const preset = fd.get("preset");
    const params = { sok: "ok", elid: name };
    if (preset !== now) Object.assign(params, { preset }, changedLimits(fd, await presetLimits(preset)));
    else Object.assign(params, changedLimits(fd, current));
    if (Object.keys(params).length === 2) { toast("O'zgarish yo'q"); return; }
    await api("user.edit", params, "");
    toast("Saqlandi"); redraw();
  } });
}

function setPassword(name) {
  drawer("Parolni o'zgartirish: " + name, [passwordField("Yangi parol"),
    h("p", { class: "muted" }, "Foydalanuvchining boshqa joylardagi sessiyalari yopiladi.")],
  { submit: "O'zgartirish", onSubmit: async (fd) => {
    await api("user.edit", { sok: "ok", elid: name, passwd: fd.get("passwd") }, "");
    toast("Parol o'zgartirildi");
  } });
}

function enter(name) { session.actAs(name); go(""); }

async function render(el, ctx) {
  const [doc, presetDoc] = await Promise.all([api("user", {}, ""), api("preset", {}, "")]);
  const presets = rows(presetDoc).map((p) => ({ key: val(p.name), label: val(p.name) }));
  const all = rows(doc);
  const redraw = ctx.redraw;
  const disk = (r) => {
    const used = +val(r.quota_used) || 0, total = +val(r.quota_total) || 0;
    return h("div", { class: "disk" }, h("span", {}, mib(used), " / ", total ? mib(total) : "∞"), bar(used, total));
  };
  el.append(list({
    title: "Foydalanuvchilar", rows: all, onOpen: (r) => editUser(val(r.name), presets, redraw),
    emptyState: "Hali foydalanuvchi yo'q — «Yangi» tugmasini bosing",
    filters: [
      { key: "all", label: "Hammasi", test: () => true },
      { key: "on", label: "Faol", test: (r) => val(r.active) === "on" },
      { key: "off", label: "To'xtatilgan", test: (r) => val(r.active) !== "on" },
    ],
    columns: [
      { label: "Login", key: "name", cell: (r) => h("b", {}, val(r.name)) },
      { label: "Holat", text: (r) => val(r.active), cell: activeTag },
      { label: "Tarif", text: (r) => (val(r.preset) === CUSTOM ? "Maxsus" : val(r.preset)) },
      ...(session.admin() ? [{ label: "Reseller", key: "owner", hideSmall: true }] : []),
      { label: "Disk", text: (r) => val(r.quota_used), cell: disk, hideSmall: true },
    ],
    actions: [
      { label: "Yangi", icon: "plus", primary: true, run: () => createUser(presets, redraw) },
      { label: "Tahrirlash", needs: () => true, run: (r) => editUser(val(r.name), presets, redraw) },
      { label: "Kirish", needs: (r) => val(r.active) === "on", run: (r) => enter(val(r.name)) },
      { label: "Parol", needs: () => true, run: (r) => setPassword(val(r.name)) },
      { label: "To'xtatish", needs: (r) => val(r.active) === "on", run: async (r) => {
        if (await confirm({ title: "Foydalanuvchini to'xtatish", ok: "To'xtatish",
          text: `${val(r.name)}: saytlari, pochtasi va FTP'si to'xtaydi, panelga kira olmaydi. Ma'lumotlar saqlanadi.` })) {
          act("To'xtatildi: " + val(r.name), () => api("user.suspend", { elid: val(r.name) }, ""), redraw);
        } } },
      { label: "Yoqish", needs: (r) => val(r.active) !== "on", run: (r) => act("Yoqildi: " + val(r.name), () => api("user.resume", { elid: val(r.name) }, ""), redraw) },
      { label: "2FA'ni o'chirish", needs: () => true, run: async (r) => {
        if (await confirm({ title: "Ikki bosqichli kirishni o'chirish", ok: "O'chirish", danger: false,
          text: `${val(r.name)} telefonini yo'qotgan bo'lsa: keyingi kirishda faqat parol so'raladi. Shaxsini tasdiqlaganingizdan keyin bajaring.` })) {
          act("Ikki bosqichli kirish o'chirildi", () => api("totp.disable", {}, val(r.name)), redraw);
        } } },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Foydalanuvchini o'chirish", ok: "Butunlay o'chirish", typed: val(r.name),
          text: `${val(r.name)} va uning barcha saytlari, pochtasi, bazalari va fayllari o'chiriladi. Buni qaytarib bo'lmaydi.` })) {
          act("O'chirildi: " + val(r.name), () => api("user.delete", { elid: val(r.name) }, ""), redraw);
        } } },
    ],
  }));
  if (ctx.params.get("new")) { history.replaceState(null, "", "#/users"); createUser(presets, redraw); }
}

page("users", { title: "Foydalanuvchilar", icon: "users", group: "manage", color: "#7c3aed",
  when: () => session.manager() && !session.acting, render });

page("presets", { title: "Tarif shablonlari", icon: "layers", group: "manage", color: "#db2777",
  when: () => session.manager() && !session.acting,
  async render(el) {
    const doc = await api("preset", {}, "");
    const show = async (name) => {
      const lim = await presetLimits(name);
      drawer("Tarif: " + name, [h("dl", { class: "facts" }, LIMITS.map((l) => [h("dt", {}, l.label), h("dd", {}, lim[l.key] && lim[l.key] !== "0" ? lim[l.key] : "∞")]),
        h("dt", {}, "SSH"), h("dd", {}, lim.limit_shell === "on" ? "ha" : "yo'q")),
      h("p", { class: "muted" }, "Tariflarni tahrirlash 8-kunda qo'shiladi.")]);
    };
    el.append(list({ title: "Tarif shablonlari", rows: rows(doc), onOpen: (r) => show(val(r.name)),
      columns: [{ label: "Nomi", key: "name", cell: (r) => h("b", {}, val(r.name)) }],
      actions: [{ label: "Ko'rish", needs: () => true, run: (r) => show(val(r.name)) }] }));
  } });
