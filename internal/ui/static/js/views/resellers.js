// Resellers (administrators): accounts that sell hosting from their own plan. Their
// totals cap what all their clients together may have.
import { h } from "../dom.js";
import { api, session, val, rows, on } from "../api.js";
import { page, go } from "../shell.js";
import { list, drawer, confirm, input, select, activeTag, bar, mib, act, toast } from "../ui.js";
import { passwordField } from "../common.js";

const NAME = "[a-z][a-z0-9_\\-]{0,30}";

function used(r, key, given, size) {
  const total = +val(r[key]) || 0, u = +val(r[given]) || 0;
  const show = (n) => (size ? mib(n) : n);
  return h("div", { class: "meter" }, h("div", { class: "small" }, h("b", {}, show(u)), h("span", { class: "muted" }, " / " + (total ? show(total) : "∞"))),
    total ? bar(u, total) : null);
}

async function edit(r, presets, redraw) {
  const create = !r;
  if (!presets.length) { toast("Avval reseller darajasidagi (24) tarif yarating", true); return; }
  drawer(create ? "Yangi reseller" : "Reseller: " + val(r.name), [
    create ? input("Login", "name", { required: true, pattern: NAME, placeholder: "agent1", autocapitalize: "none", spellcheck: "false" },
      "Kichik harf bilan boshlanadi; panelga kirish nomi.") : null,
    input("To'liq ismi", "fullname", { value: create ? "" : val(r.fullname) }),
    select("Tarif", "preset", presets.map((p) => ({ key: p, label: p })), create ? presets[0] : val(r.preset),
      "Tarif limitlari — reseller mijozlari jami oladigan eng ko'p resurs."),
    passwordField(create ? "Parol" : "Yangi parol", "passwd", create, create ? undefined : "Bo'sh qolsa, o'zgarmaydi."),
  ], { submit: create ? "Yaratish" : "Saqlash", onSubmit: async (fd) => {
    const p = { sok: "ok", fullname: fd.get("fullname") || "", preset: fd.get("preset") };
    if (create) p.name = String(fd.get("name")).trim(); else p.elid = val(r.name);
    if (fd.get("passwd")) Object.assign(p, { passwd: fd.get("passwd"), confirm: fd.get("passwd") });
    await api("reseller.edit", p, "");
    toast(create ? "Reseller yaratildi" : "Saqlandi"); redraw();
  } });
}

async function render(el, ctx) {
  const [doc, pre] = await Promise.all([api("reseller", {}, ""), api("preset", {}, "")]);
  const presets = rows(pre).filter((p) => val(p.level) === "24").map((p) => val(p.name));
  const redraw = ctx.redraw;
  el.append(list({ title: "Resellerlar", rows: rows(doc), onOpen: (r) => edit(r, presets, redraw),
    emptyState: "Hali reseller yo'q",
    columns: [
      { label: "Login", key: "name" },
      { label: "Tarif", key: "preset", hideSmall: true },
      { label: "Holat", text: (r) => val(r.active), cell: activeTag },
      { label: "Mijozlar", text: (r) => val(r.clients), cell: (r) => used(r, "limit_users", "clients") },
      { label: "Disk", text: (r) => val(r.quota_used), cell: (r) => used(r, "limit_quota", "quota_used", true) },
      { label: "Saytlar (berilgan)", text: (r) => val(r.given_webdomains), cell: (r) => used(r, "limit_webdomains", "given_webdomains"), hideSmall: true },
    ],
    actions: [
      { label: "Yangi reseller", icon: "plus", primary: true, run: () => edit(null, presets, redraw) },
      { label: "Sozlash", needs: () => true, run: (r) => edit(r, presets, redraw) },
      { label: "Brending", needs: () => true, run: (r) => go("branding", { reseller: val(r.name) }) },
      { label: "To'xtatish", needs: (r) => on(r.active), run: async (r) => {
        if (await confirm({ title: "Resellerni to'xtatish", ok: "To'xtatish", text: `${val(r.name)} va uning barcha mijozlari to'xtatiladi.` })) {
          act("To'xtatildi", () => api("reseller.suspend", { elid: val(r.name) }, ""), redraw);
        } } },
      { label: "Yoqish", needs: (r) => !on(r.active), run: (r) => act("Yoqildi", () => api("reseller.resume", { elid: val(r.name) }, ""), redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Resellerni o'chirish", ok: "O'chirish", typed: val(r.name),
          text: `${val(r.name)} va uning ${val(r.clients)} ta mijozi saytlari, pochtasi va bazalari bilan butunlay o'chiriladi.` })) {
          act("O'chirildi", () => api("reseller.delete", { elid: val(r.name) }, ""), redraw);
        } } },
    ] }));
}

page("resellers", { title: "Resellerlar", icon: "briefcase", group: "manage", color: "#7c3aed",
  when: () => session.admin() && !session.acting, render });
