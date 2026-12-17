// DNS: the account's zones and their records (served by the server's name servers).
import { h, icon } from "../dom.js";
import { api, session, val, rows } from "../api.js";
import { page, go } from "../shell.js";
import { t } from "../i18n.js";
import { list, drawer, confirm, input, select, act, toast, tag } from "../ui.js";

const TYPES = ["A", "AAAA", "CNAME", "MX", "TXT", "NS", "SRV", "CAA"];
const HINT = {
  A: "IPv4 manzil, masalan 203.0.113.7", AAAA: "IPv6 manzil", CNAME: "Boshqa nom, masalan sayt.uz",
  MX: "Pochta serveri nomi (ustuvorlik pastda)", TXT: "Matn, masalan v=spf1 a mx ~all", NS: "Nom server",
  SRV: "og'irlik port manzil, masalan 5 5060 sip.sayt.uz", CAA: '0 issue "letsencrypt.org"',
};
const COLORS = { A: "blue", AAAA: "blue", CNAME: "violet", MX: "amber", TXT: "gray", NS: "green", SRV: "pink", CAA: "red" };

async function newZone(redraw, sites) {
  const f = await api("domain.edit");
  drawer("Yangi DNS zona", [
    input("Domen", "name", { required: true, list: "dns-sites", placeholder: "mening-saytim.uz", spellcheck: "false" }),
    h("datalist", { id: "dns-sites" }, sites.map((s) => h("option", { value: s }))),
    input("IP manzil", "ip", { value: val(f.ip), required: true, pattern: "(\\d{1,3}\\.){3}\\d{1,3}", spellcheck: "false" },
      "Sayt, www va pochta shu manzilga yo'naltiriladi."),
    h("p", { class: "muted small" }, "Zonaga server nom serverlari (NS), sayt va pochta (A, MX) hamda SPF yozuvi qo'shiladi."),
  ], { submit: "Yaratish", onSubmit: async (fd) => {
    const p = { sok: "ok", name: String(fd.get("name")).trim().toLowerCase(), ip: String(fd.get("ip")).trim() };
    await api("domain.edit", p);
    toast("Zona yaratildi: " + p.name); redraw();
  } });
}

const short = (zone, name) => (name === zone ? "@" : name.endsWith("." + zone) ? name.slice(0, -zone.length - 1) : name);

function editRecord(zone, r, redraw) {
  const create = !r;
  const type = create ? "A" : val(r.rtype);
  const prio = input("Ustuvorlik", "prio", { type: "number", min: 0, max: 65535, value: create ? 10 : val(r.prio) }, "Kichik son — birinchi.");
  const hint = h("small", { class: "muted" }, HINT[type]);
  const sel = select("Turi", "rtype", TYPES.map((t) => ({ key: t, label: t })), type);
  const sync = (ty) => { prio.hidden = !(ty === "MX" || ty === "SRV"); hint.textContent = t(HINT[ty]); };
  sel.querySelector("select").addEventListener("change", (e) => sync(e.target.value));
  sync(type);
  drawer(create ? "Yangi yozuv: " + zone : "Yozuv: " + zone, [
    h("div", { class: "grid-fields" }, input("Nomi", "name", { value: create ? "@" : short(zone, val(r.name)), spellcheck: "false" },
      "@ — domenning o'zi; www — www." + zone), sel),
    input("Qiymat", "value", { required: true, value: create ? "" : val(r.value), spellcheck: "false", class: "input mono" }), hint,
    prio,
    input("TTL (soniya)", "ttl", { type: "number", min: 60, max: 604800, value: create ? 3600 : val(r.ttl) }),
  ], { submit: create ? "Qo'shish" : "Saqlash", onSubmit: async (fd) => {
    const p = { sok: "ok", plid: zone, name: fd.get("name"), rtype: fd.get("rtype"), value: fd.get("value"), ttl: fd.get("ttl") };
    if (p.rtype === "MX" || p.rtype === "SRV") p.prio = fd.get("prio");
    if (!create) p.elid = val(r.rkey);
    await api("domain.record.edit", p);
    toast(create ? "Yozuv qo'shildi" : "Saqlandi"); redraw();
  } });
}

async function records(el, zone, redraw) {
  const doc = await api("domain.record", { elid: zone });
  el.append(h("div", { class: "row files-head" }, h("a", { class: "btn small", href: "#/dns" }, icon("up", 14), "Zonalar"),
    h("h2", {}, zone)));
  el.append(list({ title: "Yozuvlar", rows: rows(doc), onOpen: (r) => editRecord(zone, r, redraw),
    emptyState: "Yozuv yo'q",
    filters: [{ key: "all", label: "Hammasi", test: () => true },
      ...["A", "MX", "TXT", "CNAME"].map((t) => ({ key: t, label: t, test: (r) => val(r.rtype) === t }))],
    columns: [
      { label: "Nomi", text: (r) => short(zone, val(r.name)), mono: true },
      { label: "Turi", key: "rtype", cell: (r) => tag(COLORS[val(r.rtype)] || "gray", val(r.rtype)) },
      { label: "Qiymat", text: (r) => (+val(r.prio) && ["MX", "SRV"].includes(val(r.rtype)) ? val(r.prio) + " " : "") + val(r.value), mono: true },
      { label: "TTL", key: "ttl", hideSmall: true },
    ],
    actions: [
      { label: "Yangi yozuv", icon: "plus", primary: true, run: () => editRecord(zone, null, redraw) },
      { label: "Sozlash", needs: () => true, run: (r) => editRecord(zone, r, redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Yozuvni o'chirish", ok: "O'chirish", text: `${val(r.rtype)} ${val(r.name)} → ${val(r.value)}` })) {
          act("O'chirildi", () => api("domain.record.delete", { plid: zone, elid: val(r.rkey) }), redraw);
        } } },
    ] }));
}

async function render(el, ctx) {
  const zone = ctx.params.get("zone");
  if (zone) return records(el, zone, ctx.redraw);
  const [doc, sites] = await Promise.all([api("domain"), api("webdomain")]);
  const have = new Set(rows(doc).map((r) => val(r.name)));
  el.append(list({ title: "DNS zonalar", rows: rows(doc), onOpen: (r) => go("dns", { zone: val(r.name) }),
    emptyState: "Hali zona yo'q. Domeningiz nom serverlarini shu serverga yo'naltirsangiz, yozuvlarni shu yerda boshqarasiz.",
    columns: [{ label: "Zona", key: "name" }, { label: "Turi", text: () => "master", hideSmall: true }],
    actions: [
      { label: "Yangi zona", icon: "plus", primary: true, run: () => newZone(ctx.redraw, rows(sites).map((s) => val(s.name)).filter((n) => !have.has(n))) },
      { label: "Yozuvlar", needs: () => true, run: (r) => go("dns", { zone: val(r.name) }) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Zonani o'chirish", ok: "O'chirish", typed: val(r.name),
          text: `${val(r.name)} zonasi barcha yozuvlari bilan o'chiriladi; domen bu serverda javob bermay qoladi.` })) {
          act("Zona o'chirildi", () => api("domain.delete", { elid: val(r.name) }), ctx.redraw);
        } } },
    ] }));
}

page("dns", { title: "DNS", icon: "dns", group: "services", color: "#64748b", when: () => session.hostingView(), render });
