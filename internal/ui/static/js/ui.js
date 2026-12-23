// Shared pieces of the pages: notices, side panels, confirmations, form fields, lists.
import { h, icon } from "./dom.js";
import { errText, val } from "./api.js";
import { t } from "./i18n.js";

// ---------------------------------------------------------------- notices
export function toast(msg, bad = false) {
  let box = document.querySelector(".toasts");
  if (!box) { box = h("div", { class: "toasts", role: "status", "aria-live": "polite" }); document.body.append(box); }
  const t = h("div", { class: "toast" + (bad ? " bad" : "") }, msg);
  box.append(t);
  // at most four on screen: the oldest leaves first
  [...box.querySelectorAll(".toast:not(.out)")].slice(0, -4).forEach((o) => { o.classList.add("out"); setTimeout(() => o.remove(), 250); });
  setTimeout(() => { t.classList.add("out"); setTimeout(() => t.remove(), 250); }, bad ? 6000 : 3500);
}

// ---------------------------------------------------------------- modal layers
const FOCUSABLE = "a[href],button:not([disabled]),input:not([disabled]):not([type=hidden]),select:not([disabled]),textarea:not([disabled]),[tabindex='0']";

/** a layer over the page (drawer or dialog) that keeps focus inside and closes on Escape */
const layers = [];
/**
 * layer(panel, onClose, guard) — guard(), when given, is asked before Escape or the veil
 * close the layer (unsaved work); only the topmost layer answers keys.
 */
export function layer(panel, onClose, guard) {
  const before = document.activeElement;
  const veil = h("div", { class: "veil" });
  let closed = false;
  const close = () => {
    if (closed) return;
    closed = true;
    veil.remove(); panel.remove(); document.removeEventListener("keydown", keys, true);
    layers.splice(layers.indexOf(panel), 1);
    if (before && before.focus) before.focus({ preventScroll: true });
    onClose && onClose();
  };
  const ask = async () => { if (!guard || (await guard())) close(); };
  const keys = (e) => {
    if (layers[layers.length - 1] !== panel || document.querySelector(".menu")) return;
    if (e.key === "Escape") { e.preventDefault(); ask(); }
    if (e.key === "Tab" && !(e.target.closest && e.target.closest("[data-tabs]"))) { // focus stays in the layer
      const f = [...panel.querySelectorAll(FOCUSABLE)];
      if (!f.length) return;
      if (e.shiftKey && document.activeElement === f[0]) { e.preventDefault(); f[f.length - 1].focus(); }
      else if (!e.shiftKey && document.activeElement === f[f.length - 1]) { e.preventDefault(); f[0].focus(); }
    }
  };
  veil.addEventListener("click", ask);
  document.addEventListener("keydown", keys, true);
  layers.push(panel);
  document.body.append(veil, panel);
  close.ask = ask;
  return close;
}

/**
 * drawer(title, fields, {submit, onSubmit, wide}) — a form in a side panel. onSubmit
 * gets the FormData; a thrown error shows in the panel and keeps it open.
 */
export function drawer(title, fields, { submit = "Saqlash", onSubmit, wide = false, danger = false } = {}) {
  const err = h("div", { class: "err", role: "alert" });
  const id = "f" + Math.random().toString(36).slice(2);
  const form = h("form", { class: "drawer-body", id, novalidate: false }, fields, err);
  const btn = onSubmit ? h("button", { class: "btn " + (danger ? "danger-solid" : "primary"), type: "submit", form: id }, submit) : null;
  const panel = h("aside", { class: "drawer" + (wide ? " wide" : ""), role: "dialog", "aria-modal": "true", "aria-label": title },
    h("header", {}, h("h2", {}, title),
      h("button", { class: "icon-btn", type: "button", "aria-label": "Yopish", onclick: () => close() }, icon("x"))),
    form,
    h("footer", {}, h("button", { class: "btn", type: "button", onclick: () => close() }, onSubmit ? "Bekor qilish" : "Yopish"), btn));
  const close = layer(panel);
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!onSubmit) return close();
    err.textContent = ""; btn.disabled = true; btn.classList.add("busy");
    try { if ((await onSubmit(new FormData(form), form)) !== false) close(); }
    catch (x) { err.textContent = errText(x); }
    finally { btn.disabled = false; btn.classList.remove("busy"); }
  });
  // focus now, not on a later frame: a deferred focus lands wherever the person (or a slow
  // page) has typed meanwhile and moves the next keys into the first field
  (form.querySelector(FOCUSABLE) || panel.querySelector(".icon-btn")).focus({ preventScroll: true });
  return { close, form, panel };
}

/**
 * confirm({title, text, ok, danger, typed}) → Promise<boolean>. With typed, the button
 * works only once that word is typed (deleting an account).
 */
export function confirm({ title, text, ok = "Tasdiqlash", danger = true, typed = "" }) {
  return new Promise((resolve) => {
    let answered = false;
    const done = (v) => { if (!answered) { answered = true; resolve(v); } };
    const okBtn = h("button", { class: "btn " + (danger ? "danger-solid" : "primary"), type: "submit", disabled: !!typed }, ok);
    const typedInput = typed ? h("input", { class: "input", autocomplete: "off", spellcheck: "false", "aria-label": "Tasdiqlash uchun yozing",
      oninput: (e) => { okBtn.disabled = e.target.value.trim() !== typed; } }) : null;
    const form = h("form", { class: "dialog", role: "alertdialog", "aria-modal": "true", "aria-label": title },
      h("h2", {}, title), h("p", {}, text),
      typed ? h("label", { class: "field" }, h("span", {}, "Tasdiqlash uchun yozing: ", h("b", { class: "mono" }, typed)), typedInput) : null,
      h("div", { class: "row end" }, h("button", { class: "btn", type: "button", onclick: () => { close(); } }, "Bekor qilish"), okBtn));
    form.addEventListener("submit", (e) => { e.preventDefault(); if (okBtn.disabled) return; done(true); close(); });
    const close = layer(form, () => done(false));
    (typedInput || okBtn).focus({ preventScroll: true });
  });
}

// ---------------------------------------------------------------- menus
/**
 * menu(at, items) — a small menu by a button (an element) or at a point ({x, y}: a
 * right click). items: {label, icon, run, danger, disabled, hint} or "-" for a line.
 */
export function menu(at, items) {
  document.querySelectorAll(".menu").forEach((m) => m.remove());
  const before = document.activeElement;
  const box = h("div", { class: "menu", role: "menu" });
  const close = (back = true) => {
    box.remove(); document.removeEventListener("mousedown", outside, true); document.removeEventListener("keydown", keys, true);
    window.removeEventListener("resize", shut); window.removeEventListener("scroll", shut, true);
    if (back && before && before.focus) before.focus({ preventScroll: true });
  };
  const shut = () => close(false);
  for (const it of items) {
    if (it === "-") { box.append(h("div", { class: "menu-sep", role: "separator" })); continue; }
    if (!it) continue;
    box.append(h("button", { type: "button", role: "menuitem", class: "menu-item" + (it.danger ? " danger" : ""), disabled: !!it.disabled,
      onclick: () => { close(); Promise.resolve().then(it.run).catch((e) => toast(errText(e), true)); } },
    it.icon ? icon(it.icon, 16) : h("span", { class: "menu-pad" }), h("span", { class: "grow" }, it.label), it.hint ? h("kbd", {}, it.hint) : null));
  }
  const buttons = () => [...box.querySelectorAll(".menu-item:not([disabled])")];
  const outside = (e) => { if (!box.contains(e.target) && !(at instanceof Element && at.contains(e.target))) close(false); };
  const keys = (e) => {
    const b = buttons(), i = b.indexOf(document.activeElement);
    if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close(); }
    else if (e.key === "ArrowDown") { e.preventDefault(); (b[i + 1] || b[0]).focus(); }
    else if (e.key === "ArrowUp") { e.preventDefault(); (b[i - 1] || b[b.length - 1]).focus(); }
    else if (e.key === "Tab") close(false);
  };
  document.body.append(box);
  const r = at instanceof Element ? at.getBoundingClientRect() : { left: at.x, right: at.x, top: at.y, bottom: at.y };
  const w = box.offsetWidth, ht = box.offsetHeight;
  const x = Math.max(8, Math.min(at instanceof Element ? r.right - w : r.left, innerWidth - w - 8));
  const y = r.bottom + 4 + ht > innerHeight - 8 ? Math.max(8, r.top - ht - 4) : r.bottom + 4;
  box.style.left = x + "px"; box.style.top = y + "px";
  document.addEventListener("mousedown", outside, true);
  document.addEventListener("keydown", keys, true);
  window.addEventListener("resize", shut); window.addEventListener("scroll", shut, true);
  const first = buttons()[0];
  if (first) first.focus({ preventScroll: true });
  return close;
}

// ---------------------------------------------------------------- form fields
export const field = (label, control, hint) =>
  h("label", { class: "field" }, h("span", {}, label), control, hint ? h("small", {}, hint) : null);
export const input = (label, name, attrs = {}, hint) =>
  field(label, h("input", { class: "input", name, autocomplete: "off", ...attrs }), hint);
export const textarea = (label, name, attrs = {}, hint) =>
  field(label, h("textarea", { class: "input mono", name, spellcheck: "false", ...attrs }), hint);
export const select = (label, name, options, selected, hint) =>
  field(label, h("select", { class: "input", name },
    options.map((o) => h("option", { value: o.key, selected: String(o.key) === String(selected) }, o.label))), hint);
export const check = (label, name, isOn, hint) =>
  h("label", { class: "check" }, h("input", { type: "checkbox", name, checked: !!isOn }), h("span", {}, label, hint ? h("small", {}, hint) : null));
export const section = (title, ...kids) => h("fieldset", { class: "section" }, h("legend", {}, title), kids);

// ---------------------------------------------------------------- small things
export const tag = (color, text, pulse = false) =>
  h("span", { class: "tag " + color + (pulse ? " pulse" : "") }, h("i", {}), text);
export const activeTag = (r) => (val(r.active) === "on" ? tag("green", "Faol") : tag("red", "To'xtatilgan"));

export function bar(used, total, color) {
  const pct = total > 0 ? Math.min(100, (used / total) * 100) : 0;
  const c = color || (pct >= 90 ? "var(--red)" : pct >= 70 ? "var(--amber)" : "var(--green)");
  return h("div", { class: "bar", role: "progressbar", "aria-valuemin": 0, "aria-valuemax": 100, "aria-valuenow": Math.round(pct) },
    h("b", { style: `transform:scaleX(${(total > 0 ? Math.max(pct, 2) : 0) / 100});background:${c}` }));
}

/** megabytes as people read them */
export function mib(n) {
  n = +n || 0;
  if (n >= 1024 * 1024) return (n / 1024 / 1024).toFixed(1).replace(/\.0$/, "") + " TB";
  if (n >= 1024) return (n / 1024).toFixed(1).replace(/\.0$/, "") + " GB";
  return Math.round(n) + " MB";
}
export function bytes(n) { return n < 1024 * 1024 ? (n < 1024 ? n + " B" : (n / 1024).toFixed(1) + " KB") : mib(n / 1024 / 1024); }
/** "∞" for a limit of 0 or none */
export const limit = (v) => (!v || v === "0" ? "∞" : v);

/** whole days from now until a date ("2027-03-01" or "2027-03-01 10:00:00") */
export function daysLeft(when) {
  const t = Date.parse(String(when).replace(" ", "T") + (String(when).length <= 10 ? "T00:00:00Z" : "Z"));
  return Number.isNaN(t) ? null : Math.floor((t - Date.now()) / 86400000);
}

export async function copyText(text, what = "Nusxa olindi") {
  try { await navigator.clipboard.writeText(text); toast(what); }
  catch (e) { toast("Nusxa olib bo'lmadi: belgilab, Ctrl+C bosing", true); }
}

/** runs a change, tells how it went, and redraws */
export async function act(done, fn, redraw) {
  try { await fn(); toast(done); redraw && redraw(); }
  catch (e) { toast(errText(e), true); }
}

export const empty = (title, text, action) =>
  h("div", { class: "empty-state" }, h("div", { class: "empty-art" }, icon("layers", 28)), h("h3", {}, title), text ? h("p", {}, text) : null, action || null);

export const skeleton = (n = 5) => h("div", { class: "box skeleton" }, Array.from({ length: n }, () => h("div", { class: "sk-row" })));

// ---------------------------------------------------------------- lists
/**
 * list({columns, rows, actions, empty, onOpen, filters, search}) — a table with a
 * toolbar. A row is chosen with a click (or arrows and Enter); actions with needs(row)
 * work on the chosen row. columns: {label, key | text(row) | cell(row), sort, mono, hideSmall}.
 */
export function list({ columns, rows, actions = [], emptyState, onOpen, filters, searchKeys = true, title }) {
  let selected = null, sortBy = null, sortDir = 1, filter = filters ? filters[0].key : null;
  const search = searchKeys ? h("input", { class: "input search", type: "search", placeholder: "Qidirish…", "aria-label": "Qidirish" }) : null;
  const buttons = actions.map((a) => {
    const b = h("button", { class: "btn" + (a.primary ? " primary" : "") + (a.danger ? " danger" : ""), type: "button",
      onclick: () => { try { Promise.resolve(a.run(selected)).catch((e) => toast(errText(e), true)); } catch (e) { toast(errText(e), true); } } }, a.icon ? icon(a.icon, 16) : null, a.label);
    b._needs = a.needs;
    return b;
  });
  const openRow = (r) => { if (onOpen) Promise.resolve().then(() => onOpen(r)).catch((e) => toast(errText(e), true)); };
  const needy = buttons.some((b) => b._needs);
  const actionsRow = !buttons.length ? null : h("div", { class: "tb-actions" },
    h("div", { class: "tb-group" }, buttons.filter((b) => !b._needs)),
    needy ? h("div", { class: "tb-group" }, buttons.filter((b) => b._needs)) : null,
    needy ? h("span", { class: "tb-hint" }, icon("chevron", 14), "Amal uchun qatorni tanlang") : null);
  const sync = () => {
    buttons.forEach((b) => { if (b._needs) b.disabled = !selected || !b._needs(selected); });
    if (actionsRow) actionsRow.classList.toggle("chosen", !!selected);
  };
  const textOf = (c, r) => String(c.text ? c.text(r) : c.key ? val(r[c.key]) : "");
  const count = h("span", { class: "count" });
  const tbody = h("tbody");
  const chips = filters ? h("div", { class: "chips", role: "tablist" }, filters.map((f) =>
    h("button", { type: "button", role: "tab", class: "chip", "aria-selected": f.key === filter ? "true" : "false",
      onclick: (e) => { filter = f.key; chips.querySelectorAll(".chip").forEach((c) => c.setAttribute("aria-selected", "false"));
        e.currentTarget.setAttribute("aria-selected", "true"); fill(); } }, f.label))) : null;
  const heads = columns.map((c) => {
    const th = h("th", { class: c.hideSmall ? "hide-sm" : "", scope: "col" }, c.label);
    if (c.sort !== false && (c.key || c.text)) {
      th.classList.add("sortable"); th.tabIndex = 0;
      const go = () => { sortDir = sortBy === c ? -sortDir : 1; sortBy = c;
        heads.forEach((x) => x.removeAttribute("aria-sort")); th.setAttribute("aria-sort", sortDir > 0 ? "ascending" : "descending"); fill(); };
      th.addEventListener("click", go);
      th.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); go(); } });
    }
    return th;
  });
  const choose = (tr, r) => {
    tbody.querySelectorAll("tr.sel").forEach((x) => { x.classList.remove("sel"); x.setAttribute("aria-selected", "false"); });
    tr.classList.add("sel"); tr.setAttribute("aria-selected", "true"); selected = r; sync();
  };
  function fill() {
    tbody.replaceChildren();
    const q = search ? search.value.trim().toLowerCase() : "";
    let shown = rows.filter((r) => (!filter || filters.find((f) => f.key === filter).test(r)) &&
      (!q || columns.some((c) => textOf(c, r).toLowerCase().includes(q))));
    if (sortBy) {
      const num = shown.every((r) => textOf(sortBy, r) === "" || !Number.isNaN(+textOf(sortBy, r)));
      shown = [...shown].sort((a, b) => {
        const x = textOf(sortBy, a), y = textOf(sortBy, b);
        return sortDir * (num ? (+x || 0) - (+y || 0) : x.localeCompare(y, "uz"));
      });
    }
    count.textContent = shown.length === rows.length ? t(`${rows.length} ta`) : `${shown.length} / ${rows.length}`;
    if (selected && !shown.includes(selected)) { selected = null; sync(); }
    if (!shown.length) {
      tbody.append(h("tr", {}, h("td", { colspan: columns.length, class: "none" }, icon(rows.length ? "search" : "layers", 28),
        rows.length ? "Qidiruvga mos hech narsa yo'q" : (emptyState || "Hech narsa yo'q"))));
      return;
    }
    shown.forEach((r, i) => {
      const tr = h("tr", { tabindex: "0", "aria-selected": "false", style: "animation-delay:" + Math.min(i * 16, 240) + "ms" },
        columns.map((c) => h("td", { class: (c.mono ? "mono " : "") + (c.hideSmall ? "hide-sm" : "") }, c.cell ? c.cell(r) : textOf(c, r))));
      if (r === selected) { tr.classList.add("sel"); tr.setAttribute("aria-selected", "true"); }
      tr.addEventListener("click", () => choose(tr, r));
      tr.addEventListener("dblclick", () => openRow(r));
      tr.addEventListener("keydown", (e) => {
        if (e.key === "Enter") { choose(tr, r); openRow(r); }
        else if (e.key === " ") { e.preventDefault(); choose(tr, r); }
        else if (e.key === "ArrowDown" && tr.nextElementSibling) { e.preventDefault(); tr.nextElementSibling.focus(); }
        else if (e.key === "ArrowUp" && tr.previousElementSibling) { e.preventDefault(); tr.previousElementSibling.focus(); }
      });
      tbody.append(tr);
    });
  }
  if (search) search.addEventListener("input", fill);
  fill(); sync();
  return h("section", { class: "box" },
    h("div", { class: "toolbar" },
      h("div", { class: "tb-head" }, title ? h("h2", {}, title) : null, count, h("div", { class: "grow" }), chips,
        search ? h("div", { class: "search-wrap" }, icon("search", 16), search) : null),
      actionsRow),
    h("div", { class: "scroll" }, h("table", { "aria-label": title || "Ro'yxat" }, h("thead", {}, h("tr", {}, heads)), tbody)));
}
