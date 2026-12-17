// Plans (presets, administrators): the limits an account gets when it is put on one.
// A changed plan applies to an account when it is moved to the plan again.
import { h } from "../dom.js";
import { api, session, val, rows } from "../api.js";
import { page } from "../shell.js";
import { list, drawer, confirm, input, select, check, section, tag, act, toast } from "../ui.js";

const GROUPS = [
  { title: "Hosting", keys: [
    ["limit_quota", "Disk (MB)"], ["limit_inodes", "Fayllar soni (inode)"], ["limit_webdomains", "Saytlar"],
    ["limit_domains", "DNS zonalar"], ["limit_emaildomains", "Pochta domenlari"], ["limit_emails", "Pochta qutilari"],
    ["limit_db", "Ma'lumotlar bazalari"], ["limit_db_users", "Baza foydalanuvchilari"], ["limit_ftp_users", "FTP foydalanuvchilar"],
    ["limit_scheduler", "Cron vazifalari"]] },
  { title: "Resurslar (AnvisGuard)", keys: [
    ["limit_cl_cpu", "CPU (%; 100 = bitta yadro)"], ["limit_cl_pmem", "RAM (MB)"], ["limit_cl_io", "Disk tezligi (KB/s)"],
    ["limit_cl_nproc", "Jarayonlar"], ["limit_cl_maxentryprocs", "Bir vaqtdagi so'rovlar"]] },
];
const RESELLER = [["limit_users", "Mijozlar"]];
const SWITCHES = [["limit_shell", "SSH kirish"], ["limit_ssl", "SSL sertifikatlar"], ["limit_php", "PHP"]];

function fields(d, reseller) {
  const num = ([k, label]) => input(label, k, { value: val(d[k]) === "0" ? "" : val(d[k]), inputmode: "numeric", pattern: "[0-9]*", placeholder: "cheklanmagan" });
  return [
    reseller ? section("Reseller", h("div", { class: "grid-fields" }, RESELLER.map(num))) : null,
    GROUPS.map((g) => section(g.title, h("div", { class: "grid-fields" }, g.keys.map(num)))),
    section("Imkoniyatlar", SWITCHES.map(([k, label]) => check(label, k, val(d[k]) !== "off"))),
  ];
}

function params(fd, reseller) {
  const p = {};
  for (const [k] of [...(reseller ? RESELLER : []), ...GROUPS.flatMap((g) => g.keys)]) p[k] = String(fd.get(k) || "").trim();
  for (const [k] of SWITCHES) p[k] = fd.get(k) ? "on" : "off";
  return p;
}

async function edit(r, redraw) {
  const create = !r;
  const d = create ? {} : await api("preset.edit", { elid: val(r.name) }, "");
  const lvl = h("div", {}, select("Kim uchun", "level", [{ key: "16", label: "Hosting mijozi" }, { key: "24", label: "Reseller" }], "16"));
  const body = h("div", {}, fields(d, !create && val(r.level) === "24"));
  if (create) lvl.querySelector("select").addEventListener("change", (e) => body.replaceChildren(...fields({}, e.target.value === "24").flat().filter(Boolean)));
  drawer(create ? "Yangi tarif" : "Tarif: " + val(r.name), [
    create ? input("Nomi", "name", { required: true, pattern: "[A-Za-z0-9][A-Za-z0-9_.\\-]{0,63}", placeholder: "start", spellcheck: "false" }) : null,
    create ? lvl : null,
    body,
    create ? null : h("p", { class: "muted small" }, "O'zgarish mavjud foydalanuvchilarga darhol tegmaydi: foydalanuvchi shu tarifga qayta o'tkazilganda qo'llanadi."),
  ], { submit: create ? "Yaratish" : "Saqlash", wide: true, onSubmit: async (fd) => {
    const reseller = create ? fd.get("level") === "24" : val(r.level) === "24";
    const p = { sok: "ok", ...params(fd, reseller) };
    if (create) Object.assign(p, { name: String(fd.get("name")).trim(), level: fd.get("level") }); else p.elid = val(r.name);
    await api("preset.edit", p, "");
    toast(create ? "Tarif yaratildi" : "Saqlandi"); redraw();
  } });
}

async function render(el, ctx) {
  const doc = await api("preset", {}, "");
  const redraw = ctx.redraw;
  el.append(list({ title: "Tarif shablonlari", rows: rows(doc), onOpen: (r) => edit(r, redraw),
    emptyState: "Hali tarif yo'q — «Yangi tarif» tugmasini bosing",
    columns: [
      { label: "Nomi", key: "name", cell: (r) => h("b", {}, val(r.name)) },
      { label: "Kim uchun", text: (r) => val(r.level), cell: (r) => (val(r.level) === "24" ? tag("violet", "Reseller") : tag("blue", "Mijoz")) },
    ],
    actions: [
      { label: "Yangi tarif", icon: "plus", primary: true, run: () => edit(null, redraw) },
      { label: "Tahrirlash", needs: () => true, run: (r) => edit(r, redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Tarifni o'chirish", ok: "O'chirish", text: `${val(r.name)} tarifi o'chiriladi. Undagi foydalanuvchilar bo'lsa, o'chirib bo'lmaydi.` })) {
          act("Tarif o'chirildi", () => api("preset.delete", { elid: val(r.name) }, ""), redraw);
        } } },
    ] }));
}

page("presets", { title: "Tarif shablonlari", icon: "layers", group: "manage", color: "#db2777",
  when: () => session.admin() && !session.acting, render });
