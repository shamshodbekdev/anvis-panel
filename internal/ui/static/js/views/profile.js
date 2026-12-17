// Profile and security: two-factor sign-in (TOTP) for the signed-in name.
import { h, svg, icon } from "../dom.js";
import { api, session, val } from "../api.js";
import { page } from "../shell.js";
import { t } from "../i18n.js";
import { drawer, input, tag, toast, copyText } from "../ui.js";

/** the QR code from the server's rows of 0 and 1, drawn as one SVG path */
export function qrImage(rowsText, label) {
  const grid = rowsText.split("\n");
  const n = grid.length, q = 4;
  let d = "";
  grid.forEach((row, y) => {
    for (let x = 0; x < row.length; x++) {
      if (row[x] !== "1") continue;
      let run = 1;
      while (row[x + run] === "1") run++;
      d += `M${x + q} ${y + q}h${run}v1h-${run}z`;
      x += run - 1;
    }
  });
  return svg("svg", { class: "qr", viewBox: `0 0 ${n + 2 * q} ${n + 2 * q}`, role: "img", "aria-label": label, "shape-rendering": "crispEdges" },
    svg("rect", { width: n + 2 * q, height: n + 2 * q, fill: "#fff" }), svg("path", { d, fill: "#000" }));
}

const groups = (s, k = 4) => s.match(new RegExp(`.{1,${k}}`, "g")).join(" ");

function downloadText(name, text) {
  const a = h("a", { href: URL.createObjectURL(new Blob([text], { type: "text/plain" })), download: name });
  document.body.append(a); a.click(); setTimeout(() => { URL.revokeObjectURL(a.href); a.remove(); }, 1000);
}

function showRecovery(codes, redraw) {
  const text = "AnvisPanel — " + t("Zaxira kodlar") + " (" + session.user + ")\n" +
    t("Har bir kod bir marta ishlaydi. Telefoningiz bo'lmaganda kirish uchun.") + "\n\n" + codes.join("\n") + "\n";
  drawer("Zaxira kodlar", [
    h("div", { class: "note good" }, icon("shield", 18), "Ikki bosqichli kirish yoqildi."),
    h("p", {}, "Telefon yo'qolsa, shu kodlar bilan kirasiz. Ularni ", h("b", {}, "hozir"), " xavfsiz joyga saqlang: qayta ko'rsatilmaydi."),
    h("ol", { class: "codes mono" }, codes.map((c) => h("li", {}, c))),
    h("div", { class: "row" },
      h("button", { class: "btn", type: "button", onclick: () => copyText(codes.join("\n"), "Kodlar nusxalandi") }, icon("copy", 14), "Nusxa olish"),
      h("button", { class: "btn", type: "button", onclick: () => downloadText("anvispanel-zaxira-kodlar.txt", text) }, "Faylga saqlash")),
  ], { submit: "Saqladim", onSubmit: async () => { redraw(); } });
}

async function setup(redraw) {
  const d = await api("totp.setup", {}, "");
  const secret = val(d.secret);
  drawer("Ikki bosqichli kirishni yoqish", [
    h("ol", { class: "steps-list" },
      h("li", {}, "Telefoningizga autentifikator ilovasini o'rnating: Google Authenticator, Microsoft Authenticator, Aegis yoki 2FAS."),
      h("li", {}, "Ilovada QR kodni skanerlang:", h("div", { class: "qr-wrap" }, qrImage(val(d.qr), "Ikki bosqichli kirish uchun QR kod")),
        h("details", { class: "more" }, h("summary", {}, "Skaner qila olmayapsizmi? Kalitni qo'lda kiriting"),
          h("div", { class: "secret" }, h("code", { class: "mono" }, groups(secret)),
            h("button", { class: "btn small", type: "button", onclick: () => copyText(secret, "Kalit nusxalandi") }, icon("copy", 14), "Nusxa")),
          h("small", { class: "muted" }, "Turi: vaqtga asoslangan (TOTP), 6 raqam, 30 soniya."))),
      h("li", {}, "Ilova ko'rsatayotgan 6 xonali kodni kiriting:",
        input("Kod", "code", { required: true, inputmode: "numeric", autocomplete: "one-time-code", pattern: "[0-9 ]{6,7}",
          maxlength: 7, placeholder: "123 456", class: "input code" }))),
  ], { submit: "Yoqish", wide: true, onSubmit: async (fd) => {
    const r = await api("totp.enable", { code: String(fd.get("code")).replace(/\s/g, "") }, "");
    showRecovery(val(r.recovery).split(/\s+/).filter(Boolean), redraw);
  } });
}

function disable(redraw) {
  drawer("Ikki bosqichli kirishni o'chirish", [
    h("p", {}, "Tasdiqlash uchun ilovadagi joriy kodni yoki zaxira kodlardan birini kiriting."),
    input("Kod", "code", { required: true, autocomplete: "one-time-code", maxlength: 9, placeholder: "123456 yoki ABCD-EFGH", class: "input code" }),
    h("p", { class: "muted" }, "O'chirilgandan keyin hisobingizga faqat parol bilan kiriladi."),
  ], { submit: "O'chirish", danger: true, onSubmit: async (fd) => {
    await api("totp.disable", { code: String(fd.get("code")).trim() }, "");
    toast("Ikki bosqichli kirish o'chirildi"); redraw();
  } });
}

async function render(el, ctx) {
  const t = await api("totp", {}, "");
  const enabled = val(t.enabled) === "on";
  const left = +val(t.recovery) || 0;
  const role = session.admin() ? "Administrator" : session.manager() ? "Reseller" : "Hosting hisobi";
  el.append(
    h("section", { class: "box pad profile" },
      h("div", { class: "avatar big", "aria-hidden": "true" }, (session.user[0] || "?").toUpperCase()),
      h("div", {}, h("h2", {}, session.user), h("p", { class: "muted" }, role))),
    h("section", { class: "box pad" },
      h("div", { class: "row between" },
        h("div", {}, h("h2", { class: "with-icon" }, icon("shield", 18), "Ikki bosqichli kirish"),
          h("p", { class: "muted" }, "Paroldan tashqari telefoningizdagi ilova beradigan kod so'raladi: parol o'g'irlansa ham hisobingizga kira olmaydilar.")),
        enabled ? tag("green", "Yoqilgan") : tag("gray", "O'chirilgan")),
      enabled ? h("div", { class: "row" },
        h("span", { class: left <= 2 ? "warn" : "muted" }, `Ishlatilmagan zaxira kodlar: ${left} ta`),
        h("div", { class: "grow" }),
        h("button", { class: "btn danger", type: "button", onclick: () => disable(ctx.redraw) }, "O'chirish"))
        : h("div", { class: "row" }, h("button", { class: "btn primary", type: "button", onclick: () => setup(ctx.redraw).catch((e) => toast(e.message, true)) },
          icon("shield", 16), "Yoqish")),
      enabled && left <= 2 ? h("p", { class: "warn" }, "Zaxira kodlar kam qoldi: yangilarini olish uchun o'chirib, qayta yoqing.") : null,
      h("p", { class: "muted small" }, "Ikki bosqichli kirish yoqilgan hisob uchun API orqali faqat parol bilan murojaat qilish (authinfo) ham yopiladi.")));
}

page("profile", { title: "Profil va xavfsizlik", icon: "shield", group: "account", color: "#059669", render });
