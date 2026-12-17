// Certificates of an account: Let's Encrypt orders and their progress, uploaded and
// temporary ones, how long each is valid.
import { h } from "../dom.js";
import { api, session, val, orig, rows, on } from "../api.js";
import { page, route } from "../shell.js";
import { list, drawer, confirm, input, textarea, tag, act, toast, daysLeft } from "../ui.js";
import { orderCert } from "./sites.js";

function state(r) {
  if (on(r.letsencrypt_processing) || on(r.letsencrypt_verifying)) {
    return on(r.letsencrypt_has_error) ? tag("amber", "Qayta urinmoqda", true) : tag("blue", "Berilmoqda…", true);
  }
  if (on(r.letsencrypt_failed)) return tag("red", "Berilmadi");
  if (orig(r.type) !== "ssl_existing") return tag("gray", "Vaqtinchalik");
  const d = daysLeft(val(r.valid_after));
  if (d !== null && d < 0) return tag("red", "Muddati o'tgan");
  if (d !== null && d < 21) return tag("amber", `${d} kun qoldi`);
  return tag("green", "Amalda");
}

function upload(redraw) {
  drawer("Sertifikat yuklash", [
    h("p", { class: "muted" }, "Boshqa markazdan olingan sertifikat. Maxfiy kalit faqat serverda saqlanadi va qayta ko'rsatilmaydi."),
    input("Nomi", "crtname", { required: true, pattern: "[A-Za-z0-9._\\-]+", placeholder: "masalan: mysite_2027" }),
    textarea("Sertifikat (PEM)", "crt", { required: true, rows: 6, placeholder: "-----BEGIN CERTIFICATE-----" }),
    textarea("Maxfiy kalit (PEM)", "key", { required: true, rows: 6, placeholder: "-----BEGIN PRIVATE KEY-----" }),
    textarea("Oraliq sertifikatlar zanjiri (ixtiyoriy)", "cacrt", { rows: 4 }),
  ], { submit: "Yuklash", wide: true, onSubmit: async (fd) => {
    await api("sslcert.setcrt", { sok: "ok", crtname: fd.get("crtname"), crt: fd.get("crt"), key: fd.get("key"), cacrt: fd.get("cacrt") });
    toast("Sertifikat yuklandi"); redraw();
  } });
}

let timer = 0;
async function render(el, ctx) {
  clearTimeout(timer);
  const [doc, sites] = await Promise.all([api("sslcert"), api("webdomain")]);
  const all = rows(doc);
  const owner = session.acting || session.user;
  const sitesList = rows(sites).filter((r) => on(r.active)).map((r) => val(r.name));
  el.append(list({
    title: "SSL sertifikatlar", rows: all,
    emptyState: "Sertifikat yo'q — saytingiz uchun Let's Encrypt'dan bepul oling",
    columns: [
      { label: "Nomi", key: "key", cell: (r) => h("b", {}, val(r.key)) },
      { label: "Holat", text: (r) => val(r.valid_after), cell: state },
      { label: "Turi", text: (r) => (on(r.is_letsencrypt) ? "Let's Encrypt" : orig(r.type) === "ssl_existing" ? "Yuklangan" : "Vaqtinchalik"), hideSmall: true },
      { label: "Nomlar", key: "info", hideSmall: true },
      { label: "Amal qiladi", key: "valid_after", mono: true },
      { label: "Saytlar", key: "webdomains", hideSmall: true },
    ],
    actions: [
      ...(sitesList.length ? [{ label: "Let's Encrypt", primary: true, run: () => {
        if (sitesList.length === 1) return orderCert(owner, sitesList[0]);
        const pick = drawer("Qaysi sayt uchun?", [h("div", { class: "pick" }, sitesList.map((s) =>
          h("button", { class: "btn", type: "button", onclick: () => { pick.close(); orderCert(owner, s); } }, s)))]);
      } }] : []),
      { label: "Yuklash", run: () => upload(ctx.redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Sertifikatni o'chirish", ok: "O'chirish",
          text: `${val(r.key)} o'chiriladi.` + (val(r.webdomains) ? ` Uni ishlatayotgan saytlar: ${val(r.webdomains)}.` : "") })) {
          act("O'chirildi", () => api("sslcert.delete", { elid: val(r.key) }), ctx.redraw);
        } } },
    ],
  }));
  // orders in progress: look again in a few seconds, while this page is open
  if (all.some((r) => on(r.letsencrypt_processing) || on(r.letsencrypt_verifying))) {
    el.append(h("p", { class: "muted live" }, "Buyurtma bajarilmoqda — sahifa o'zi yangilanadi."));
    timer = setTimeout(() => { if (route().id === "ssl" && !ctx.stale()) ctx.redraw(); }, 4000);
  }
}

page("ssl", { title: "SSL sertifikatlar", icon: "lock", group: "hosting", color: "#059669",
  when: () => session.hostingView(), render });
