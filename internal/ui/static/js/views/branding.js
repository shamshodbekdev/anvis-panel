// Branding: administrators set the server's look (and any reseller's); a reseller sets
// the look its clients see: name, accent colour, logo and its own panel address.
import { h } from "../dom.js";
import { api, apiForm, session, val, errText } from "../api.js";
import { page } from "../shell.js";
import { input, check, section, field, toast } from "../ui.js";
import { loadBrand } from "../brand.js";

async function render(el, ctx) {
  const reseller = session.admin() ? ctx.params.get("reseller") || "" : "";
  const d = await api("branding", reseller ? { elid: reseller } : {}, "");
  const ownLook = !reseller;
  const forServer = val(d.editable) === "server";
  const color = h("input", { type: "color", name: "color", class: "swatch", value: val(d.color) || "#4f46e5", "aria-label": "Asosiy rang" });
  const useColor = check("O'z rangim", "use_color", !!val(d.color), "O'chirilsa, standart rang ishlatiladi.");
  const logoInput = h("input", { type: "file", name: "logo", accept: "image/png,image/jpeg,image/webp", class: "input" });
  const preview = h("div", { class: "brand-preview" },
    h("img", { src: val(d.logo) || "/logo.svg", alt: "" }), h("b", {}, val(d.name) || "AnvisPanel"));
  const err = h("div", { class: "err", role: "alert" });
  const form = h("form", { class: "box stack form-box" },
    h("h2", {}, forServer ? "Server ko'rinishi" : reseller ? "Reseller ko'rinishi: " + reseller : "Mijozlaringiz ko'radigan ko'rinish"),
    h("p", { class: "muted" }, forServer ? "Panel nomi, rangi va logotipi — barcha foydalanuvchilar uchun (resellerlar o'zinikini qo'ymagan bo'lsa)."
      : "Mijozlaringiz panelga kirganda shu nom, rang va logotipni ko'radi."),
    preview,
    input("Panel nomi", "name", { value: val(d.name), maxlength: 40, placeholder: "AnvisPanel" }),
    section("Rang", h("div", { class: "row" }, color, useColor)),
    section("Logotip", field("PNG, JPEG yoki WebP, 256 KB gacha", logoInput),
      val(d.logo) ? check("Logotipni olib tashlash", "logo_delete", false) : null),
    !forServer ? input("O'z manzilingiz (ixtiyoriy)", "domain", { value: val(d.domain), placeholder: "panel.mening-hostingim.uz", spellcheck: "false" },
      "Bu manzil serverga yo'naltirilsa, kirish sahifasi ham sizning ko'rinishingizda ochiladi.") : null,
    err,
    h("div", { class: "row end" }, h("button", { class: "btn primary", type: "submit" }, "Saqlash")));
  color.addEventListener("input", () => { useColor.querySelector("input").checked = true; preview.style.setProperty("--brand", color.value); });
  form.addEventListener("submit", async (e) => {
    e.preventDefault(); err.textContent = "";
    const fd = new FormData(form);
    const out = new FormData();
    out.set("sok", "ok");
    if (reseller) out.set("elid", reseller);
    out.set("name", String(fd.get("name") || "").trim());
    out.set("color", fd.get("use_color") ? color.value : "");
    if (!forServer) out.set("domain", String(fd.get("domain") || "").trim());
    if (fd.get("logo_delete")) out.set("logo_delete", "on");
    const f = logoInput.files[0];
    if (f) out.set("logo", f, f.name);
    try {
      await apiForm("branding.edit", out, "");
      toast("Saqlandi");
      if (ownLook && forServer) await loadBrand();
      ctx.redraw();
    } catch (x) { err.textContent = errText(x); }
  });
  el.append(form);
}

page("branding", { title: "Brending", icon: "palette", group: "manage", color: "#db2777",
  when: () => session.manager() && !session.acting, render });
