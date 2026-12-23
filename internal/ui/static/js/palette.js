// The command palette: every page the person may open and the panel's own actions (theme,
// language, sign out), found by typing. Ctrl+K (⌘K) or "/" opens it anywhere; arrows move,
// Enter runs, Escape closes.
import { h, icon } from "./dom.js";
import { layer } from "./ui.js";
import { t, LANGS, lang } from "./i18n.js";

let open = null;

/** items: [{group, label, hint, icon, color, run}] */
export function palette(items) {
  if (open) return;
  const input = h("input", { type: "search", placeholder: "Sahifa yoki amalni qidiring…", "aria-label": "Qidirish",
    autocomplete: "off", spellcheck: "false", role: "combobox", "aria-expanded": "true", "aria-controls": "pal-list" });
  const list = h("div", { class: "pal-list", id: "pal-list", role: "listbox" });
  const box = h("div", { class: "palette", role: "dialog", "aria-modal": "true", "aria-label": "Buyruqlar" },
    h("label", { class: "pal-input" }, icon("search", 20), input, h("kbd", {}, "Esc")),
    list,
    h("div", { class: "pal-foot" }, h("span", {}, h("kbd", {}, "↑"), h("kbd", {}, "↓"), "tanlash"),
      h("span", {}, h("kbd", {}, "Enter"), "ochish"), h("span", {}, h("kbd", {}, "Esc"), "yopish")));
  let shown = [], at = 0;
  const close = layer(box, () => { open = null; });
  open = close;
  const run = (it) => { close(); Promise.resolve().then(it.run); };
  const mark = () => list.querySelectorAll(".pal-item").forEach((b, i) => {
    b.classList.toggle("on", i === at); b.setAttribute("aria-selected", String(i === at));
    if (i === at) b.scrollIntoView({ block: "nearest" });
  });
  const fill = () => {
    const q = input.value.trim().toLowerCase();
    shown = items.filter((it) => !q || [it.label, it.hint, it.group].some((s) => s && t(s).toLowerCase().includes(q)));
    at = 0;
    list.replaceChildren();
    if (!shown.length) { list.append(h("div", { class: "pal-none" }, "Hech narsa topilmadi")); return; }
    let group = null;
    shown.forEach((it, i) => {
      if (it.group !== group) { group = it.group; list.append(h("div", { class: "pal-group" }, group)); }
      list.append(h("button", { type: "button", class: "pal-item", role: "option", onclick: () => run(it),
        onmousemove: () => { if (at !== i) { at = i; mark(); } } },
      h("span", { class: "nav-ico", style: "--c:" + (it.color || "var(--blue)") }, icon(it.icon || "chevron", 16)),
      h("span", {}, it.label), it.hint ? h("small", {}, it.hint) : null));
    });
    mark();
  };
  input.addEventListener("input", fill);
  input.addEventListener("keydown", (e) => {
    if (e.key === "ArrowDown") { e.preventDefault(); at = (at + 1) % Math.max(shown.length, 1); mark(); }
    else if (e.key === "ArrowUp") { e.preventDefault(); at = (at - 1 + shown.length) % Math.max(shown.length, 1); mark(); }
    else if (e.key === "Enter" && shown[at]) { e.preventDefault(); run(shown[at]); }
  });
  fill();
  input.focus();
}

/** Ctrl+K, ⌘K or "/" (outside a field) opens the palette with what items() gives */
export function paletteKeys(items) {
  document.addEventListener("keydown", (e) => {
    const typing = e.target.closest && e.target.closest("input, textarea, select, [contenteditable]");
    if (((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") || (e.key === "/" && !typing && !e.ctrlKey && !e.metaKey)) {
      const it = items();
      if (!it) return;
      e.preventDefault();
      if (open) open(); else palette(it);
    }
  });
}

/** the languages as palette entries */
export const langItems = (choose) => LANGS.filter(([k]) => k !== lang)
  .map(([k, label]) => ({ group: "Amallar", label, hint: "Til", icon: "language", color: "var(--pink)", run: () => choose(k) }));
