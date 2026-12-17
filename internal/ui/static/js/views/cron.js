// Cron jobs of the account: a schedule (with ready choices) and a command.
import { h } from "../dom.js";
import { api, session, val, rows, on } from "../api.js";
import { page } from "../shell.js";
import { list, drawer, confirm, input, select, check, activeTag, act, toast } from "../ui.js";

const PRESETS = [
  { key: "* * * * *", label: "Har daqiqa" },
  { key: "*/5 * * * *", label: "Har 5 daqiqada" },
  { key: "*/15 * * * *", label: "Har 15 daqiqada" },
  { key: "0 * * * *", label: "Har soat boshida" },
  { key: "0 3 * * *", label: "Har kuni 03:00 da" },
  { key: "0 3 * * 1", label: "Har dushanba 03:00 da" },
  { key: "0 3 1 * *", label: "Har oyning 1-kuni 03:00 da" },
  { key: "custom", label: "O'zim yozaman" },
];

/** a schedule as people read it */
export function describe(s) {
  const p = PRESETS.find((x) => x.key === s);
  if (p && p.key !== "custom") return p.label;
  return { "@reboot": "Server yonganda", "@hourly": "Har soat", "@daily": "Har kuni", "@weekly": "Har hafta", "@monthly": "Har oy" }[s] || s;
}

function edit(r, redraw) {
  const create = !r;
  const current = create ? "*/5 * * * *" : val(r.interval);
  const preset = PRESETS.some((p) => p.key === current) ? current : "custom";
  const fields = String(current).split(/\s+/);
  const expert = h("div", { class: "grid-fields five", hidden: preset !== "custom" },
    ["Daqiqa", "Soat", "Kun", "Oy", "Hafta kuni"].map((l, i) =>
      input(l, ["input_min", "input_hour", "input_dmonth", "input_month", "input_dweek"][i],
        { value: fields.length === 5 ? fields[i] : i ? "*" : current, class: "input mono", spellcheck: "false" })));
  const sel = select("Qachon", "preset", PRESETS, preset);
  sel.querySelector("select").addEventListener("change", (e) => { expert.hidden = e.target.value !== "custom"; });
  drawer(create ? "Yangi cron vazifa" : "Cron vazifa", [
    input("Buyruq", "command", { required: true, value: create ? "" : val(r.command), class: "input mono", spellcheck: "false",
      placeholder: "/usr/bin/php ~/www/sayt.uz/cron.php" }, "Hisobingiz nomidan ishga tushadi."),
    sel, expert,
    input("Izoh", "description", { value: create ? "" : val(r.description) }),
    check("Yoqilgan", "active", create ? true : on(r.active)),
  ], { submit: create ? "Yaratish" : "Saqlash", wide: true, onSubmit: async (fd) => {
    const p = { sok: "ok", command: String(fd.get("command")).trim(), description: fd.get("description") || "",
      active: fd.get("active") ? "on" : "off", schedule_type: "type_expert" };
    if (!create) p.elid = val(r.key);
    if (fd.get("preset") === "custom") {
      for (const k of ["input_min", "input_hour", "input_dmonth", "input_month", "input_dweek"]) p[k] = String(fd.get(k) || "*").trim();
    } else {
      const f = String(fd.get("preset")).split(" ");
      ["input_min", "input_hour", "input_dmonth", "input_month", "input_dweek"].forEach((k, i) => { p[k] = f[i]; });
    }
    await api("scheduler.edit", p);
    toast(create ? "Vazifa yaratildi" : "Saqlandi"); redraw();
  } });
}

async function render(el, ctx) {
  const doc = await api("scheduler");
  const redraw = ctx.redraw;
  el.append(list({ title: "Cron vazifalari", rows: rows(doc), onOpen: (r) => edit(r, redraw),
    emptyState: "Hali vazifa yo'q",
    columns: [
      { label: "Qachon", text: (r) => val(r.interval), cell: (r) => h("span", { title: val(r.interval) }, describe(val(r.interval))) },
      { label: "Buyruq", key: "command", mono: true },
      { label: "Izoh", key: "description", hideSmall: true },
      { label: "Holat", text: (r) => val(r.active), cell: activeTag },
    ],
    actions: [
      { label: "Yangi", icon: "plus", primary: true, run: () => edit(null, redraw) },
      { label: "Sozlash", needs: () => true, run: (r) => edit(r, redraw) },
      { label: "To'xtatish", needs: (r) => on(r.active), run: (r) => act("To'xtatildi", () => api("scheduler.suspend", { elid: val(r.key) }), redraw) },
      { label: "Yoqish", needs: (r) => !on(r.active), run: (r) => act("Yoqildi", () => api("scheduler.resume", { elid: val(r.key) }), redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Vazifani o'chirish", ok: "O'chirish", text: val(r.command) })) {
          act("O'chirildi", () => api("scheduler.delete", { elid: val(r.key) }), redraw);
        } } },
    ] }));
}

page("cron", { title: "Cron", icon: "clock", group: "services", color: "#db2777", when: () => session.hostingView(), render });
