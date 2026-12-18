// The first page: for an account, what it uses of its plan and what needs attention;
// for administrators, the server's accounts and sites and the latest actions.
import { h, icon } from "../dom.js";
import { api, session, val, orig, rows, on } from "../api.js";
import { page, go } from "../shell.js";
import { bar, mib, tag, daysLeft, empty } from "../ui.js";

const USAGE = [
  { key: "limit_quota", label: "Disk", icon: "db", color: "#4f46e5", size: true },
  { key: "limit_webdomains", label: "Saytlar", icon: "globe", color: "#0891b2" },
  { key: "limit_emails", label: "Pochta qutilari", icon: "mail", color: "#d97706" },
  { key: "limit_db", label: "Ma'lumotlar bazalari", icon: "db", color: "#0ea5e9" },
  { key: "limit_ftp_users", label: "FTP", icon: "ftp", color: "#a855f7" },
  { key: "limit_scheduler", label: "Cron vazifalari", icon: "clock", color: "#db2777" },
];

function stat({ label, icon: ic, color }, value, sub, meter) {
  return h("div", { class: "stat", style: "--c:" + color },
    h("div", { class: "stat-head" }, h("span", { class: "stat-ico" }, icon(ic, 18)), h("span", {}, label)),
    h("div", { class: "stat-value" }, value), sub ? h("div", { class: "stat-sub" }, sub) : null, meter || null);
}

async function hosting(el) {
  const [usage, sites, certs] = await Promise.all([api("userstat"), api("webdomain"), api("sslcert")]);
  const u = new Map(rows(usage).map((r) => [orig(r.name), r]));
  const cards = USAGE.map((x) => {
    const r = u.get(x.key);
    const used = r ? +val(r.usages_used) || 0 : 0, total = r ? +val(r.usages_total) || 0 : 0;
    const show = (n) => (x.size ? mib(n) : n);
    return stat(x, show(used), total ? "/ " + show(total) : "cheklanmagan", bar(used, total, total ? undefined : x.color));
  });
  const s = rows(sites), c = rows(certs);
  const attention = [];
  for (const r of s) {
    if (!on(r.active)) attention.push([tag("red", "To'xtatilgan"), val(r.name), "Sayt ishlamayapti", "sites"]);
    else if (!on(r.secure)) attention.push([tag("amber", "HTTP"), val(r.name), "HTTPS yoqilmagan — Let's Encrypt sertifikati bepul", "sites"]);
    else if (val(r.ssl_status_le_issued_error)) attention.push([tag("red", "SSL"), val(r.name), "Sertifikat berilmadi", "ssl"]);
  }
  for (const r of c) {
    const d = daysLeft(val(r.valid_after));
    if (orig(r.type) === "ssl_existing" && d !== null && d < 21) {
      attention.push([tag(d < 7 ? "red" : "amber", d < 0 ? "Muddati o'tgan" : d + " kun"), val(r.key), "Sertifikat muddati tugayapti", "ssl"]);
    }
  }
  el.append(
    h("div", { class: "hello" }, h("h2", {}, "Salom, ", h("b", {}, session.acting || session.user)),
      h("p", { class: "muted" }, "Hosting hisobingizning holati")),
    h("div", { class: "stats" }, cards),
    h("div", { class: "grid2" },
      h("section", { class: "box pad" }, h("h2", {}, "E'tibor talab qiladi"),
        attention.length ? h("ul", { class: "issues" }, attention.slice(0, 8).map(([t, name, text, to]) =>
          h("li", {}, t, h("div", {}, h("b", {}, name), h("small", {}, text)),
            h("button", { class: "btn small", type: "button", onclick: () => go(to) }, "Ochish"))))
          : h("div", { class: "ok-state" }, icon("shield", 22), h("span", {}, "Hammasi joyida: saytlar ishlayapti, sertifikatlar amalda."))),
      h("section", { class: "box pad" }, h("h2", {}, "Tezkor amallar"),
        h("div", { class: "quick" },
          h("button", { class: "quick-btn", type: "button", style: "--c:#0891b2", onclick: () => go("sites", { new: "1" }) }, icon("plus"), "Yangi sayt"),
          h("button", { class: "quick-btn", type: "button", style: "--c:#059669", onclick: () => go("ssl") }, icon("lock"), "SSL sertifikatlar"),
          h("button", { class: "quick-btn", type: "button", style: "--c:#d97706", onclick: () => go("mail") }, icon("mail"), "Pochta"),
          h("button", { class: "quick-btn", type: "button", style: "--c:#7c3aed", onclick: () => go("profile") }, icon("shield"), "Xavfsizlik")))));
}

async function server(el) {
  const [users, sites, presets, journal, setup] = await Promise.all([api("user"), api("webdomain"),
    session.admin() ? api("preset") : Promise.resolve({}),
    session.admin() ? api("journal", { limit: 8 }) : Promise.resolve({}),
    session.admin() ? api("setup").catch(() => ({})) : Promise.resolve({})]);
  const u = rows(users), s = rows(sites);
  const active = u.filter((r) => on(r.active)).length;
  const https = s.filter((r) => on(r.secure)).length;
  const disk = u.reduce((a, r) => a + (+val(r.quota_used) || 0), 0);
  el.append(
    h("div", { class: "hello" }, h("h2", {}, "Salom, ", h("b", {}, session.user)),
      h("p", { class: "muted" }, session.admin() ? "Server holati" : "Mijozlaringiz holati")),
    session.admin() && val(setup.done) === "off" ? h("div", { class: "note setup-note" }, icon("list", 16),
      h("span", {}, h("b", {}, "Serverni sozlash tugallanmagan. "), "Panel nomi, nom serverlari, birinchi tarif va ikki bosqichli kirish."),
      h("a", { class: "btn small primary", href: "#/setup" }, "Davom ettirish")) : "", // append() writes null as "null"
    h("div", { class: "stats" },
      stat({ label: "Foydalanuvchilar", icon: "users", color: "#7c3aed" }, u.length, `${active} faol · ${u.length - active} to'xtatilgan`,
        bar(active, u.length, "#7c3aed")),
      stat({ label: "Saytlar", icon: "globe", color: "#0891b2" }, s.length, `${https} tasi HTTPS bilan`, bar(https, s.length, "#0891b2")),
      stat({ label: "Disk (jami)", icon: "db", color: "#4f46e5" }, mib(disk), "foydalanuvchilar ishlatayotgani"),
      session.admin() ? stat({ label: "Tarif shablonlari", icon: "layers", color: "#db2777" }, rows(presets).length, "foydalanuvchiga beriladigan") : null),
    h("div", { class: "grid2" },
      h("section", { class: "box pad" }, h("h2", {}, "Tezkor amallar"),
        h("div", { class: "quick" },
          h("button", { class: "quick-btn", type: "button", style: "--c:#7c3aed", onclick: () => go("users", { new: "1" }) }, icon("plus"), "Yangi foydalanuvchi"),
          h("button", { class: "quick-btn", type: "button", style: "--c:#0891b2", onclick: () => go("sites") }, icon("globe"), "Barcha saytlar"),
          session.admin() ? h("button", { class: "quick-btn", type: "button", style: "--c:#64748b", onclick: () => go("journal") }, icon("activity"), "Jurnal") : null,
          h("button", { class: "quick-btn", type: "button", style: "--c:#059669", onclick: () => go("profile") }, icon("shield"), "Xavfsizlik"))),
      session.admin() ? h("section", { class: "box pad" }, h("h2", {}, "So'nggi amallar"),
        rows(journal).length ? h("ul", { class: "feed" }, rows(journal).map((r) => h("li", {},
          h("span", { class: "dot " + (val(r.result) === "ok" ? "green" : "red") }),
          h("div", {}, h("b", {}, val(r.func)), " ", h("span", {}, val(r.target)),
            h("small", {}, val(r.user), " · ", val(r.time), " UTC"))))) : empty("Hali amal yo'q")) : null));
}

page("", { title: "Bosh sahifa", icon: "home", group: "main", color: "#4f46e5",
  render: (el) => (session.hostingView() ? hosting(el) : server(el)) });
