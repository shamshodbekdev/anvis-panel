// Sign-in: name and password, then — when the name has two-factor sign-in on — the
// code from the authenticator app (or a recovery code).
import { h, icon } from "../dom.js";
import { api, session, val, errText } from "../api.js";
import { brand, loadBrand } from "../brand.js";
import { t } from "../i18n.js";
import { page, render, langPicker } from "../shell.js";

const txtNode = (s) => document.createTextNode(s);

// the left half: who runs the panel and what it does, drawn here (no pictures to load)
function showcase() {
  const feat = (ic, c, title, text) => h("li", {}, h("span", { class: "auth-feat-ico", style: "--c:" + c }, icon(ic, 18)),
    h("div", {}, h("b", {}, title), h("small", {}, text)));
  const tile = (ic, c, w) => h("div", { class: "mock-row" }, h("span", { class: "mock-dot", style: "--c:" + c }, icon(ic, 13)),
    h("span", { class: "mock-line", style: "width:" + w }), h("span", { class: "mock-pill", style: "--c:" + c }));
  return h("aside", { class: "auth-art" },
    h("div", { class: "auth-orbs", "aria-hidden": "true" }, h("i", { class: "o1" }), h("i", { class: "o2" }), h("i", { class: "o3" })),
    h("div", { class: "auth-grid", "aria-hidden": "true" }),
    h("div", { class: "brand big auth-brand" }, h("img", { src: brand.logo, alt: "" }), h("span", {}, brand.name)),
    h("div", { class: "auth-pitch" },
      h("h2", {}, "Saytlar, pochta va ma'lumotlar bazalari — bitta panelda"),
      h("p", {}, "Tez, xavfsiz va tushunarli boshqaruv: har bir amal serverda sizning hisobingiz nomidan bajariladi."),
      h("div", { class: "mock", "aria-hidden": "true" },
        h("div", { class: "mock-head" }, h("i", {}), h("i", {}), h("i", {}), h("span", { class: "mock-url" })),
        h("div", { class: "mock-stats" },
          ["#818cf8", "#34d399", "#f472b6"].map((c, k) => h("div", { class: "mock-stat", style: "--c:" + c },
            h("span", { class: "mock-line short" }), h("span", { class: "mock-num" }, ["12", "99.9%", "4.2 GB"][k]),
            h("span", { class: "mock-spark", style: "--w:" + [72, 90, 48][k] + "%" })))),
        tile("globe", "#818cf8", "62%"), tile("lock", "#34d399", "48%"), tile("mail", "#f472b6", "56%"), tile("db", "#fbbf24", "40%")),
      h("ul", { class: "auth-feats" },
        feat("shield", "#34d399", "Ikki bosqichli himoya", "Parol o'g'irlansa ham hisobingiz xavfsiz"),
        feat("lock", "#818cf8", "Bepul SSL sertifikatlari", "Let's Encrypt bilan avtomatik yangilanadi"),
        feat("folder", "#fbbf24", "Fayl menejeri va muharrir", "Brauzerning o'zida yuklash, tahrirlash, arxivlash"),
        feat("language", "#f472b6", "Uch tilda", "O'zbek, rus va ingliz tillarida"))),
    h("small", { class: "auth-copy" }, `© ${new Date().getFullYear()} ${brand.name}`));
}

function themeButton() {
  const dark = document.documentElement.classList.contains("dark");
  return h("button", { class: "icon-btn", type: "button", title: dark ? "Yorug' mavzu" : "Qorong'i mavzu", "aria-label": dark ? "Yorug' mavzu" : "Qorong'i mavzu",
    onclick: () => { const d = document.documentElement.classList.toggle("dark"); localStorage.setItem("anvis.theme", d ? "dark" : "light"); render(); } },
  icon(dark ? "sun" : "moon"));
}

function card(...kids) {
  return h("div", { class: "auth" }, showcase(),
    h("main", { class: "auth-main" },
      h("div", { class: "auth-tools" }, h("div", { class: "brand auth-mini" }, h("img", { src: brand.logo, alt: "" }), h("span", {}, brand.name)),
        h("div", { class: "grow" }), langPicker(), themeButton()),
      h("div", { class: "login-card" }, kids),
      h("small", { class: "auth-foot" }, icon("lock", 13), "Ulanish shifrlangan. Parolingizni hech kimga bermang.")));
}

/** a field with an icon in front */
const withIcon = (ic, control, extra) => h("div", { class: "input-icon" }, icon(ic, 17), control, extra || null);

function view() {
  const err = h("div", { class: "err", role: "alert" });
  const btn = h("button", { class: "btn primary wide big", type: "submit" }, h("span", {}, "Kirish"), icon("arrowRight", 17));
  const pw = h("input", { class: "input", name: "password", type: "password", autocomplete: "current-password", required: true, placeholder: "Parolingiz" });
  const caps = h("small", { class: "caps", hidden: true }, icon("up", 13), "Caps Lock yoqilgan");
  const eye = h("button", { class: "eye", type: "button", "aria-label": "Parolni ko'rsatish", title: "Parolni ko'rsatish", "aria-pressed": "false",
    onclick: () => {
      const show = pw.type === "password";
      pw.type = show ? "text" : "password";
      eye.setAttribute("aria-pressed", String(show));
      eye.setAttribute("aria-label", t(show ? "Parolni yashirish" : "Parolni ko'rsatish")); eye.title = t(show ? "Parolni yashirish" : "Parolni ko'rsatish");
      eye.replaceChildren(icon(show ? "eyeOff" : "eye", 17)); pw.focus();
    } }, icon("eye", 17));
  const capsCheck = (e) => { if (e.getModifierState) caps.hidden = !e.getModifierState("CapsLock"); };
  pw.addEventListener("keydown", capsCheck); pw.addEventListener("keyup", capsCheck);
  pw.addEventListener("blur", () => { caps.hidden = true; });
  const form = h("form", { class: "stack" },
    h("div", { class: "auth-hello" }, h("h1", {}, "Hisobingizga kiring"), h("p", { class: "muted" }, "Davom etish uchun login va parolingizni kiriting.")),
    h("label", { class: "field" }, h("span", {}, "Login"),
      withIcon("user", h("input", { class: "input", name: "username", autocomplete: "username", required: true, autofocus: true, autocapitalize: "none",
        spellcheck: "false", placeholder: "Foydalanuvchi nomi" }))),
    h("label", { class: "field" }, h("span", {}, "Parol"), withIcon("key", pw, eye), caps),
    err, btn);
  const root = card(form);
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const fd = new FormData(form);
    await attempt(fd.get("username"), fd.get("password"), "", btn, err, (step) => root.querySelector(".login-card").replaceChildren(...step));
  });
  return root;
}

async function attempt(username, password, totp, btn, err, show) {
  btn.disabled = true; btn.classList.add("busy"); err.textContent = "";
  try {
    const d = await api("auth", { username, password, totp: totp || undefined });
    session.start(val(d.auth), val(d.user), val(d.level));
    await loadBrand();
    if (!location.hash || location.hash === "#/login") location.hash = "#/";
    render();
  } catch (x) {
    if (x.type === "auth" && x.object === "totp") {
      if (!totp) { show(codeStep(username, password)); return; }
      err.textContent = t("Kod noto'g'ri yoki allaqachon ishlatilgan");
    } else if (x.type === "auth" && x.object === "throttle") {
      err.textContent = t("Juda ko'p muvaffaqiyatsiz urinish. " + x.message.replace(/^.*try again in (\d+) min.*$/, "$1 daqiqadan keyin qayta urinib ko'ring."));
    } else {
      err.textContent = x.type === "auth" ? t("Login yoki parol noto'g'ri") : errText(x);
    }
    const c = err.closest(".login-card"); // a short shake: the answer was no
    if (c) { c.classList.remove("shake"); void c.offsetWidth; c.classList.add("shake"); }
  } finally { btn.disabled = false; btn.classList.remove("busy"); }
}

function codeStep(username, password) {
  let recovery = false;
  const err = h("div", { class: "err", role: "alert" });
  const btn = h("button", { class: "btn primary wide", type: "submit" }, "Tasdiqlash");
  const code = h("input", { class: "input code", name: "totp", required: true, autocomplete: "one-time-code",
    inputmode: "numeric", pattern: "[0-9 ]{6,7}", maxlength: 7, placeholder: "123 456", "aria-label": "Tasdiqlash kodi" });
  const hint = h("p", { class: "muted" }, "Autentifikator ilovangizdagi 6 xonali kodni kiriting.");
  const swap = h("button", { class: "link", type: "button", onclick: () => {
    recovery = !recovery;
    code.value = "";
    if (recovery) {
      code.removeAttribute("inputmode"); code.setAttribute("pattern", "[A-Za-z2-7]{4}-?[A-Za-z2-7]{4}");
      code.setAttribute("maxlength", "9"); code.setAttribute("placeholder", "ABCD-EFGH"); code.setAttribute("autocomplete", "off");
      hint.textContent = t("Ikki bosqichli kirishni yoqqaningizda berilgan zaxira kodlardan birini kiriting. Har bir kod bir marta ishlaydi.");
      swap.textContent = t("Ilovadagi koddan foydalanish");
    } else {
      code.setAttribute("inputmode", "numeric"); code.setAttribute("pattern", "[0-9 ]{6,7}");
      code.setAttribute("maxlength", "7"); code.setAttribute("placeholder", "123 456"); code.setAttribute("autocomplete", "one-time-code");
      hint.textContent = t("Autentifikator ilovangizdagi 6 xonali kodni kiriting.");
      swap.textContent = t("Telefon yo'qmi? Zaxira koddan foydalaning");
    }
    code.focus();
  } }, "Telefon yo'qmi? Zaxira koddan foydalaning");
  const form = h("form", { class: "stack" },
    h("div", { class: "step-icon" }, icon("shield", 26)),
    h("h1", {}, "Ikki bosqichli tasdiqlash"), hint,
    h("label", { class: "field" }, h("span", {}, "Kod"), code), err, btn, swap,
    h("button", { class: "link muted", type: "button", onclick: () => render() }, "← Boshqa hisob bilan kirish"));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    await attempt(username, password, code.value.trim(), btn, err, () => {});
    code.select();
  });
  requestAnimationFrame(() => code.focus());
  return [h("div", { class: "auth-who" }, h("span", { class: "avatar" }, (username[0] || "?").toUpperCase()), h("div", {}, h("b", {}, txtNode(username)),
    h("small", {}, "Hisob"))), form];
}

page("login", { title: "Kirish", render: view });
