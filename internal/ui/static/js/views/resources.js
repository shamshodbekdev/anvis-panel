// Resources (AnvisGuard, observe mode): what accounts use against their plan's CPU,
// memory, process and disk-speed limits, and what enforcement would set.
import { h, icon } from "../dom.js";
import { api, session, val, rows } from "../api.js";
import { page, go } from "../shell.js";
import { list, bar, tag, drawer } from "../ui.js";
import { sparkline } from "../common.js";

const fmt = (v, unit) => (v === "" || v === undefined ? "—" : (+v).toLocaleString("uz") + (unit ? " " + unit : ""));

function meter(used, limit, unit) {
  const u = +used || 0, l = +limit || 0;
  return h("div", { class: "meter" }, h("div", { class: "row between small" }, h("b", {}, fmt(u, unit)),
    h("span", { class: "muted" }, l ? "/ " + fmt(l, unit) : "cheklanmagan")), bar(u, l));
}

function observeNote() {
  return h("div", { class: "note" }, icon("shield", 16), h("span", {},
    h("b", {}, "Kuzatuv rejimi. "), "AnvisGuard hozircha faqat o'lchaydi: tarif limitidan oshgan daqiqalar belgilanadi, lekin hech narsa cheklanmaydi."));
}

async function history(el, name) {
  const d = await api("anvisguard.history", { hours: 24, ...(name ? { elid: name } : {}) }, name ? "" : undefined);
  const pts = rows(d);
  const at = (r) => +val(r.at);
  const chart = (title, key, unit, limit, color) => h("section", { class: "box chart" },
    h("div", { class: "row between" }, h("h2", {}, title), h("span", { class: "muted small" }, "so'nggi 24 soat")),
    pts.length > 1 ? sparkline(pts.map((r) => ({ x: at(r), y: +val(r[key]) || 0 })), { limit: +limit || 0, color, label: title }) :
      h("p", { class: "muted" }, "Ma'lumot hali yig'ilmoqda (har daqiqada bitta o'lchov)."),
    h("div", { class: "row small muted" }, "Hozir: ", h("b", {}, fmt(pts.length ? val(pts[pts.length - 1][key]) : "", unit)),
      +limit ? [" · limit: ", h("b", {}, fmt(limit, unit))] : null));
  const over = pts.filter((r) => val(r.over)).length;
  el.append(h("div", { class: "grid2" },
    chart("Protsessor", "cpu", "%", val(d.limit_cl_cpu), "var(--blue)"),
    chart("Xotira", "mem_mb", "MB", val(d.limit_cl_pmem), "var(--violet)"),
    chart("Jarayonlar", "procs", "", val(d.limit_cl_nproc), "var(--cyan)"),
    chart("Disk tezligi", "io_kbs", "KB/s", val(d.limit_cl_io), "var(--amber)")));
  el.append(h("p", { class: over ? "warn" : "muted" }, over ? `So'nggi 24 soatda ${over} daqiqa tarif limitidan oshgan.` : "So'nggi 24 soatda limitdan oshilmagan."));
}

function enforce(r) {
  const props = val(r.enforce).split("; ").filter(Boolean);
  drawer("Cheklov rejimida: " + val(r.name), [
    h("p", { class: "muted" }, "AnvisGuard yoqilganda bu hisob uchun quyidagilar o'rnatiladi (systemd slice va PHP-FPM pool):"),
    props.length ? h("ul", { class: "plain-list mono" }, props.map((p) => h("li", {}, p))) : h("p", {}, "Tarifda resurs limitlari yo'q."),
  ]);
}

async function render(el, ctx) {
  el.append(observeNote());
  if (session.hostingView()) return history(el, "");
  const name = ctx.params.get("account");
  if (name) {
    el.append(h("div", { class: "row files-head" }, h("a", { class: "btn small", href: "#/resources" }, icon("up", 14), "Hamma hisoblar"), h("h2", {}, name)));
    return history(el, name);
  }
  const doc = await api("anvisguard", {}, "");
  el.append(list({ title: "Hisoblar bo'yicha resurslar", rows: rows(doc), onOpen: (r) => go("resources", { account: val(r.name) }),
    emptyState: "Hosting hisoblari yo'q",
    filters: [{ key: "all", label: "Hammasi", test: () => true },
      { key: "over", label: "Limitdan oshgan", test: (r) => +val(r.over_minutes) > 0 }],
    columns: [
      { label: "Hisob", key: "name" },
      { label: "Protsessor", text: (r) => val(r.cpu), cell: (r) => meter(val(r.cpu), val(r.limit_cl_cpu), "%") },
      { label: "Xotira", text: (r) => val(r.mem_mb), cell: (r) => meter(val(r.mem_mb), val(r.limit_cl_pmem), "MB") },
      { label: "Jarayonlar", text: (r) => val(r.procs), cell: (r) => meter(val(r.procs), val(r.limit_cl_nproc), "") },
      { label: "24 soat cho'qqisi", text: (r) => val(r.cpu_max), cell: (r) => h("span", { class: "small" }, fmt(val(r.cpu_max), "%") + " · " + fmt(val(r.mem_max), "MB")), hideSmall: true },
      { label: "Oshgan", text: (r) => val(r.over_minutes), cell: (r) => (+val(r.over_minutes) ? tag("amber", val(r.over_minutes) + " daq") : tag("green", "yo'q")) },
    ],
    actions: [
      { label: "Grafik", icon: "chart", needs: () => true, run: (r) => go("resources", { account: val(r.name) }) },
      { label: "Cheklov rejimida", needs: () => true, run: enforce },
    ] }));
}

page("resources", { title: "Resurslar", icon: "chart", group: "hosting", color: "#7c3aed", render });
