// Sign-in: name and password, then — when the name has two-factor sign-in on — the
// code from the authenticator app (or a recovery code).
import { h, icon } from "../dom.js";
import { api, session, val, errText } from "../api.js";
import { brand, loadBrand } from "../brand.js";
import { t } from "../i18n.js";
import { page, render, langPicker } from "../shell.js";

function card(...kids) {
  return h("div", { class: "login" },
    h("div", { class: "login-art", "aria-hidden": "true" }, h("i", { class: "o1" }), h("i", { class: "o2" }), h("i", { class: "o3" })),
    h("div", { class: "login-card" }, h("div", { class: "login-lang" }, langPicker()),
      h("div", { class: "brand big" }, h("img", { src: brand.logo, alt: "" }),
        h("div", {}, brand.name, h("small", {}, "Hosting boshqaruv paneli"))), kids));
}

function view() {
  const err = h("div", { class: "err", role: "alert" });
  const btn = h("button", { class: "btn primary wide", type: "submit" }, "Kirish");
  const form = h("form", { class: "stack" },
    h("h1", {}, "Hisobingizga kiring"),
    h("label", { class: "field" }, h("span", {}, "Login"),
      h("input", { class: "input", name: "username", autocomplete: "username", required: true, autofocus: true, autocapitalize: "none", spellcheck: "false" })),
    h("label", { class: "field" }, h("span", {}, "Parol"),
      h("input", { class: "input", name: "password", type: "password", autocomplete: "current-password", required: true })),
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
  return [h("div", { class: "brand big" }, h("img", { src: brand.logo, alt: "" }), h("div", {}, brand.name, h("small", {}, username))), form];
}

page("login", { title: "Kirish", render: view });
