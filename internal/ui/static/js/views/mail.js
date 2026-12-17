// Mail: the account's mail domains (catch-all, DKIM) and mailboxes (password, size,
// aliases, forwarding).
import { h } from "../dom.js";
import { api, session, val, rows, on } from "../api.js";
import { page } from "../shell.js";
import { list, drawer, confirm, input, select, check, section, activeTag, mib, act, toast, copyText } from "../ui.js";
import { passwordField, tabs } from "../common.js";

const LOCAL = "[a-zA-Z0-9._+\\-]{1,64}";

async function newDomain(redraw, sites) {
  drawer("Yangi pochta domeni", [
    sites.length ? select("Domen", "name", sites.map((n) => ({ key: n, label: n })), sites[0]) :
      input("Domen", "name", { required: true, placeholder: "mening-saytim.uz", spellcheck: "false" }),
    select("Mavjud bo'lmagan manzilga kelgan xat", "defaction", [
      { key: "ignore", label: "Jimgina tashlab yuborish" },
      { key: "error", label: "Jo'natuvchiga xato qaytarish" },
      { key: "redir_email", label: "Boshqa manzilga yo'naltirish" }], "ignore"),
    input("Yo'naltirish manzili", "redirval", { type: "email", placeholder: "info@mening-saytim.uz" }, "Faqat «yo'naltirish» tanlanganda."),
    check("DKIM imzosi", "dkim", true, "Xatlar spamga tushmasligi uchun; DNS'ga TXT yozuv qo'shiladi."),
  ], { submit: "Yaratish", onSubmit: async (fd) => {
    const p = { sok: "ok", name: String(fd.get("name")).trim().toLowerCase(), defaction: fd.get("defaction"),
      dkim: fd.get("dkim") ? "on" : "off" };
    if (p.defaction === "redir_email") p.redirval = String(fd.get("redirval") || "").trim();
    await api("emaildomain.edit", p);
    toast("Pochta domeni yaratildi: " + p.name); redraw();
  } });
}

async function editDomain(name, redraw) {
  const d = await api("emaildomain.edit", { elid: name });
  const txt = val(d.dkim_txt);
  drawer("Pochta domeni: " + name, [
    select("Mavjud bo'lmagan manzilga kelgan xat", "defaction", [
      { key: "ignore", label: "Jimgina tashlab yuborish" },
      { key: "error", label: "Jo'natuvchiga xato qaytarish" },
      { key: "redir_email", label: "Boshqa manzilga yo'naltirish" }], val(d.defaction) || "ignore"),
    input("Yo'naltirish manzili", "redirval", { type: "email", value: val(d.redirval) }),
    check("DKIM imzosi", "dkim", on(d.dkim)),
    txt ? section("DNS uchun DKIM yozuvi",
      h("p", { class: "muted small" }, "Domen DNS'ida TXT yozuv sifatida qo'shing (nomi: dkim._domainkey):"),
      h("div", { class: "secret" }, h("code", { class: "mono" }, txt),
        h("button", { class: "btn small", type: "button", onclick: () => copyText(txt) }, "Nusxa"))) : null,
  ], { onSubmit: async (fd) => {
    const p = { sok: "ok", elid: name, defaction: fd.get("defaction"), dkim: fd.get("dkim") ? "on" : "off" };
    if (p.defaction === "redir_email") p.redirval = String(fd.get("redirval") || "").trim();
    await api("emaildomain.edit", p);
    toast("Saqlandi"); redraw();
  } });
}

async function newBox(redraw, domains) {
  if (!domains.length) { toast("Avval pochta domenini yarating", true); return; }
  drawer("Yangi pochta qutisi", [
    h("div", { class: "grid-fields" },
      input("Nomi", "name", { required: true, pattern: LOCAL, placeholder: "info", autocapitalize: "none", spellcheck: "false" }),
      select("Domen", "domainname", domains.map((n) => ({ key: n, label: "@" + n })), domains[0])),
    passwordField("Parol", "passwd"),
    input("Hajm chegarasi (MB)", "maxsize", { type: "number", min: 0, value: 0 }, "0 — cheklanmagan."),
    input("Qo'shimcha nomlar (alias)", "aliases", { placeholder: "sales support", spellcheck: "false" }, "Shu qutiga keladigan boshqa nomlar."),
    input("Nusxasini yuborish", "forward", { placeholder: "boshqa@pochta.uz", spellcheck: "false" }, "Vergul bilan bir nechta manzil."),
  ], { submit: "Yaratish", onSubmit: async (fd) => {
    const name = String(fd.get("name")).trim().toLowerCase(), dom = fd.get("domainname");
    await api("email.edit", { sok: "ok", name, domainname: dom, passwd: fd.get("passwd"), confirm: fd.get("passwd"),
      maxsize: fd.get("maxsize") || "0", aliases: fd.get("aliases") || "", forward: fd.get("forward") || "" });
    toast("Pochta qutisi yaratildi: " + name + "@" + dom); redraw();
  } });
}

function editBox(r, redraw) {
  const addr = val(r.name);
  drawer("Pochta qutisi: " + addr, [
    h("dl", { class: "facts" }, h("dt", {}, "Band"), h("dd", {}, mib(val(r.used)) + (+val(r.maxsize) ? " / " + mib(val(r.maxsize)) : "")),
      h("dt", {}, "Kirish"), h("dd", { class: "mono" }, "IMAP/SMTP: " + location.hostname + ", login — to'liq manzil")),
    passwordField("Yangi parol", "passwd", false, "Bo'sh qolsa, o'zgarmaydi."),
    input("Hajm chegarasi (MB)", "maxsize", { type: "number", min: 0, value: val(r.maxsize) || 0 }),
    input("Nusxasini yuborish", "forward", { value: val(r.forward), spellcheck: "false" }),
    check("Faqat yo'naltirish (qutida saqlamaslik)", "dontsave", on(r.dontsave)),
    input("Izoh", "note", { value: val(r.note) }),
  ], { onSubmit: async (fd) => {
    const p = { sok: "ok", elid: addr, maxsize: fd.get("maxsize") || "0", forward: fd.get("forward") || "",
      dontsave: fd.get("dontsave") ? "on" : "off", note: fd.get("note") || "" };
    if (fd.get("passwd")) Object.assign(p, { passwd: fd.get("passwd"), confirm: fd.get("passwd") });
    await api("email.edit", p);
    toast("Saqlandi"); redraw();
  } });
}

async function render(el, ctx) {
  const [doms, boxes, sites] = await Promise.all([api("emaildomain"), api("email"), api("webdomain")]);
  const domains = rows(doms).map((r) => val(r.name));
  const free = rows(sites).map((r) => val(r.name)).filter((n) => !domains.includes(n));
  const redraw = ctx.redraw;
  const tab = ctx.params.get("tab") || "boxes";
  el.append(tabs("mail", tab, [{ key: "boxes", label: "Pochta qutilari" }, { key: "domains", label: "Domenlar" }]));
  if (tab === "domains") {
    el.append(list({ title: "Pochta domenlari", rows: rows(doms), onOpen: (r) => editDomain(val(r.name), redraw),
      emptyState: "Hali pochta domeni yo'q — sayt domeningiz uchun yarating",
      columns: [{ label: "Domen", key: "name" }, { label: "Holat", text: (r) => val(r.active), cell: activeTag }],
      actions: [
        { label: "Yangi domen", icon: "plus", primary: true, run: () => newDomain(redraw, free) },
        { label: "Sozlash", needs: () => true, run: (r) => editDomain(val(r.name), redraw) },
        { label: "To'xtatish", needs: (r) => on(r.active), run: (r) => act("To'xtatildi", () => api("emaildomain.suspend", { elid: val(r.name) }), redraw) },
        { label: "Yoqish", needs: (r) => !on(r.active), run: (r) => act("Yoqildi", () => api("emaildomain.resume", { elid: val(r.name) }), redraw) },
        { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
          if (await confirm({ title: "Pochta domenini o'chirish", ok: "O'chirish", typed: val(r.name),
            text: `${val(r.name)} va undagi barcha pochta qutilari xatlari bilan o'chiriladi.` })) {
            act("O'chirildi", () => api("emaildomain.delete", { elid: val(r.name) }), redraw);
          } } },
      ] }));
    return;
  }
  el.append(list({ title: "Pochta qutilari", rows: rows(boxes), onOpen: (r) => editBox(r, redraw),
    emptyState: domains.length ? "Hali pochta qutisi yo'q" : "Avval «Domenlar» bo'limida pochta domenini yarating",
    filters: [{ key: "all", label: "Hammasi", test: () => true }, { key: "off", label: "To'xtatilgan", test: (r) => !on(r.active) }],
    columns: [
      { label: "Manzil", key: "name" },
      { label: "Holat", text: (r) => val(r.active), cell: activeTag },
      { label: "Band", text: (r) => val(r.used), cell: (r) => mib(val(r.used)) },
      { label: "Yo'naltirish", key: "forward", hideSmall: true },
    ],
    actions: [
      { label: "Yangi quti", icon: "plus", primary: true, run: () => newBox(redraw, domains) },
      { label: "Sozlash", needs: () => true, run: (r) => editBox(r, redraw) },
      { label: "To'xtatish", needs: (r) => on(r.active), run: (r) => act("To'xtatildi", () => api("email.suspend", { elid: val(r.name) }), redraw) },
      { label: "Yoqish", needs: (r) => !on(r.active), run: (r) => act("Yoqildi", () => api("email.resume", { elid: val(r.name) }), redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Pochta qutisini o'chirish", ok: "O'chirish", text: `${val(r.name)} va undagi barcha xatlar o'chiriladi.` })) {
          act("O'chirildi", () => api("email.delete", { elid: val(r.name) }), redraw);
        } } },
    ] }));
}

page("mail", { title: "Pochta", icon: "mail", group: "services", color: "#d97706", when: () => session.hostingView(), render });
