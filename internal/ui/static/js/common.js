// Pieces several pages share.
import { h, icon } from "./dom.js";
import { field, copyText } from "./ui.js";
import { t } from "./i18n.js";

/** a strong random password (no look-alike letters) */
export function newPassword(n = 16) {
  const abc = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789";
  const r = crypto.getRandomValues(new Uint32Array(n));
  return Array.from(r, (x) => abc[x % abc.length]).join("");
}

/** a password input with show/hide and a generator */
export function passwordField(label = "Parol", name = "passwd", required = true, hint = "Kamida 8 belgi. «Yaratish» kuchli parol beradi.") {
  const inp = h("input", { class: "input mono", name, type: "password", required, minlength: 8,
    autocomplete: "new-password", spellcheck: "false" });
  const show = h("button", { class: "btn small", type: "button", onclick: () => {
    inp.type = inp.type === "password" ? "text" : "password"; show.textContent = t(inp.type === "password" ? "Ko'rsatish" : "Yashirish");
  } }, "Ko'rsatish");
  const gen = h("button", { class: "btn small", type: "button", onclick: () => {
    inp.value = newPassword(); inp.type = "text"; show.textContent = t("Yashirish"); copyText(inp.value, "Parol yaratildi va nusxa olindi");
  } }, icon("key", 14), "Yaratish");
  return field(label, h("div", { class: "row" }, inp, show, gen), hint);
}

/** tabs between the views of one page (#/<page>?tab=<key>) */
export function tabs(pageId, current, items) {
  return h("nav", { class: "tabs", "aria-label": "Bo'limlar" }, items.map((t) =>
    h("a", { href: "#/" + pageId + "?tab=" + t.key, class: "tab" + (t.key === current ? " on" : ""),
      "aria-current": t.key === current ? "page" : false }, t.label)));
}

/** a small line chart (SVG): points [{x, y}], a limit line when given */
export function sparkline(points, { max, limit, color = "var(--blue)", height = 120, label = "" } = {}) {
  const W = 600, H = height, pad = 4;
  const top = Math.max(max || 0, limit || 0, ...points.map((p) => p.y), 1);
  const xs = points.map((p) => p.x), x0 = Math.min(...xs), x1 = Math.max(...xs, x0 + 1);
  const X = (x) => pad + ((x - x0) / (x1 - x0)) * (W - 2 * pad);
  const Y = (y) => H - pad - (y / top) * (H - 2 * pad);
  const NS = "http://www.w3.org/2000/svg";
  const el = (tag, attrs) => { const e = document.createElementNS(NS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); return e; };
  const svgEl = el("svg", { viewBox: `0 0 ${W} ${H}`, class: "spark", role: "img", "aria-label": label, preserveAspectRatio: "none" });
  if (points.length > 1) {
    const d = points.map((p, i) => (i ? "L" : "M") + X(p.x).toFixed(1) + " " + Y(p.y).toFixed(1)).join(" ");
    svgEl.append(el("path", { d: d + ` L${X(x1).toFixed(1)} ${H - pad} L${X(x0).toFixed(1)} ${H - pad} Z`, fill: color, opacity: "0.12" }));
    svgEl.append(el("path", { d, fill: "none", stroke: color, "stroke-width": "2", "vector-effect": "non-scaling-stroke" }));
  }
  if (limit) svgEl.append(el("line", { x1: 0, x2: W, y1: Y(limit), y2: Y(limit), stroke: "var(--red)", "stroke-dasharray": "6 5",
    "stroke-width": "1.5", "vector-effect": "non-scaling-stroke" }));
  return svgEl;
}
