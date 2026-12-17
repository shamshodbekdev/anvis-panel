// The panel's languages: Uzbek is written in the pages; Russian and English come from
// the dictionaries (i18n/ru.js, i18n/en.js), applied where text becomes a page (dom.js).
// A key may hold {} for a part that changes ("{} ta" → "{} шт."). A text "Label: value"
// whose label is a key is translated by its label.
import ru from "./i18n/ru.js";
import en from "./i18n/en.js";

export const LANGS = [["uz", "O'zbekcha"], ["ru", "Русский"], ["en", "English"]];
const DICTS = { ru, en };

// Uzbek unless a language was chosen (the browser's own often says English for people
// who read the panel in Uzbek)
const pick = () => {
  const saved = localStorage.getItem("anvis.lang");
  return LANGS.some(([k]) => k === saved) ? saved : "uz";
};

export let lang = "uz";
let exact = null, patterns = [];
const esc = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");

function load() {
  const d = DICTS[lang];
  exact = d ? new Map(Object.entries(d)) : null;
  patterns = d ? Object.keys(d).filter((k) => k.includes("{}"))
    .sort((a, b) => b.replace(/\{\}/g, "").length - a.replace(/\{\}/g, "").length)
    .map((k) => [new RegExp("^" + k.split("{}").map(esc).join("([\\s\\S]*?)") + "$"), d[k]]) : [];
  document.documentElement.lang = lang;
}

function core(s) {
  let out = exact.get(s);
  if (out !== undefined) return out;
  for (const [re, tr] of patterns) {
    const m = s.match(re);
    if (m) { let i = 1; return tr.replace(/\{\}/g, () => m[i++]); }
  }
  const c = s.indexOf(": ");
  if (c > 0) {
    const label = exact.get(s.slice(0, c + 1));
    if (label !== undefined) return label + " " + s.slice(c + 2);
  }
  return undefined;
}

/** the text in the chosen language (the text itself when there is no translation) */
export function t(text) {
  if (!exact || typeof text !== "string") return text;
  const s = text.trim();
  if (!s) return text;
  const out = core(s);
  if (out === undefined) return text;
  return text.slice(0, text.length - text.trimStart().length) + out + text.slice(text.trimEnd().length);
}

export function setLang(l) {
  lang = LANGS.some(([k]) => k === l) ? l : "uz";
  localStorage.setItem("anvis.lang", lang);
  load();
}

lang = pick();
load();
