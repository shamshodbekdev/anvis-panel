// First-run setup (administrators): the panel's name, the name servers of hosted zones,
// a first plan and two-factor sign-in, each with what is done and what is left.
import { h, icon } from "../dom.js";
import { api, session, val, on, errText } from "../api.js";
import { page, go } from "../shell.js";
import { tag, toast } from "../ui.js";
import { loadBrand } from "../brand.js";

function step(n, title, done, text, body) {
  return h("section", { class: "box pad setup-step" + (done ? " done" : "") },
    h("div", { class: "row between" }, h("h2", {}, h("span", { class: "step-no" }, done ? icon("shield", 14) : String(n)), title),
      done ? tag("green", "Bajarildi") : tag("amber", "Qoldi")),
    h("p", { class: "muted" }, text), body);
}

function inline(name, value, placeholder, save, attrs = {}) {
  const err = h("div", { class: "err", role: "alert" });
  const inp = h("input", { class: "input", name, value, placeholder, spellcheck: "false", ...attrs });
  const form = h("form", { class: "row inline-form" }, inp, h("button", { class: "btn primary", type: "submit" }, "Saqlash"), err);
  form.addEventListener("submit", async (e) => {
    e.preventDefault(); err.textContent = "";
    try { await save(inp.value.trim()); } catch (x) { err.textContent = errText(x); }
  });
  return form;
}

async function render(el, ctx) {
  const d = await api("setup", {}, "");
  const redraw = ctx.redraw;
  const steps = [on(d.step_name), on(d.step_ns), on(d.step_plan), on(d.step_totp)];
  el.append(h("div", { class: "hello" }, h("h2", {}, "Serverni sozlash"),
    h("p", { class: "muted" }, `${steps.filter(Boolean).length} / ${steps.length} bajarildi. Har bir qadamni keyin ham o'zgartirish mumkin.`)));
  el.append(
    step(1, "Panel nomi", steps[0], "Mijozlar kirish sahifasida va menyuda shu nomni ko'radi. Rang va logotip — «Brending» bo'limida.",
      inline("name", val(d.name), "Mening hostingim", async (v) => {
        await api("branding.edit", { sok: "ok", name: v }, "");
        await loadBrand(); toast("Saqlandi"); redraw();
      }, { maxlength: 40, required: true })),
    step(2, "Nom serverlari", steps[1], "Yangi DNS zonalarga yoziladigan NS'lar (2–6 ta). Domenlar shu nomlarga yo'naltiriladi.",
      inline("ns", val(d.ns), "ns1.mening-hostingim.uz ns2.mening-hostingim.uz", async (v) => {
        await api("setup", { sok: "ok", ns: v }, ""); toast("Saqlandi"); redraw();
      }, { required: true })),
    step(3, "Birinchi tarif", steps[2], "Mijoz yaratishda beriladigan limitlar: disk, saytlar, pochta, bazalar, CPU va RAM.",
      h("button", { class: "btn", type: "button", onclick: () => go("presets") }, icon("layers", 16), "Tariflarga o'tish")),
    step(4, "Ikki bosqichli kirish", steps[3], "Administrator hisobi uchun: parol o'g'irlansa ham panelga kira olmaydilar.",
      h("button", { class: "btn", type: "button", onclick: () => go("profile") }, icon("shield", 16), "Profilga o'tish")),
    h("div", { class: "row end" }, on(d.done)
      ? h("button", { class: "btn", type: "button", onclick: async () => { await api("setup", { sok: "ok", done: "off" }, ""); redraw(); } }, "Bosh sahifada yana ko'rsatish")
      : h("button", { class: "btn primary", type: "button", onclick: async () => {
        await api("setup", { sok: "ok", done: "on" }, ""); toast("Sozlash yakunlandi"); go("");
      } }, "Sozlashni yakunlash")));
}

page("setup", { title: "Serverni sozlash", icon: "list", group: "manage", color: "#0891b2",
  when: () => session.admin() && !session.acting, render });
