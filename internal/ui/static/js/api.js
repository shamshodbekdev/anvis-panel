// The panel's pages talk to /ispmgr like every other client: func=…, out=json, the
// session id as auth=. What they may do is decided there, never here.

import { t } from "./i18n.js";

const store = sessionStorage;

export const session = {
  get id() { return store.getItem("anvis.sid") || ""; },
  get user() { return store.getItem("anvis.user") || ""; },
  get level() { return +(store.getItem("anvis.level") || 0); },
  /** the account staff act for (su=), or "" */
  get acting() { return store.getItem("anvis.su") || ""; },
  start(id, user, level) {
    store.setItem("anvis.sid", id); store.setItem("anvis.user", user);
    store.setItem("anvis.level", String(level)); store.removeItem("anvis.su");
  },
  actAs(name) { name ? store.setItem("anvis.su", name) : store.removeItem("anvis.su"); },
  clear() { store.removeItem("anvis.sid"); store.removeItem("anvis.user"); store.removeItem("anvis.level"); store.removeItem("anvis.su"); },
  /** administrators and resellers manage accounts */
  manager() { return this.level >= 24; },
  admin() { return this.level >= 30; },
  /** whose hosting the pages show: an account itself, or the one staff act for */
  hostingView() { return !this.manager() || !!this.acting; },
};

export class ApiError extends Error {
  constructor(type, object, msg) { super(msg || type); this.type = type; this.object = object; }
}

let onExpired = () => {};
/** what to do when the session ends under us (back to sign-in) */
export function whenExpired(fn) { onExpired = fn; }

/**
 * api("webdomain", {…}) → the answer's doc. With su (default: the account staff act
 * for) the call is made for that account.
 */
export async function api(fn, params = {}, su = session.acting) {
  const body = new URLSearchParams({ func: fn, out: "json" });
  if (session.id && fn !== "auth") body.set("auth", session.id);
  if (su && fn !== "auth") body.set("su", su);
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null) continue;
    if (Array.isArray(v)) v.forEach((x) => body.append(k, x));
    else body.set(k, v);
  }
  return send(body);
}

/** a multipart call (file uploads) */
export async function apiForm(fn, form, su = session.acting) {
  return send(multipart(fn, form, su));
}

function multipart(fn, form, su) {
  // the server reads the fields up to the first file and streams the file: so the call's
  // own fields go first, then the plain fields, then the files
  const out = new FormData();
  out.set("func", fn); out.set("out", "json");
  if (session.id) out.set("auth", session.id);
  if (su) out.set("su", su);
  const files = [];
  for (const [k, v] of form.entries()) {
    if (["func", "out", "auth", "su"].includes(k)) continue;
    if (typeof v === "string") out.append(k, v); else if (v.name || v.size) files.push([k, v]);
  }
  for (const [k, v] of files) out.append(k, v, v.name);
  return out;
}

async function send(body) {
  let res;
  try {
    res = await fetch("/ispmgr", { method: "POST", body, credentials: "omit", cache: "no-store" });
  } catch (e) {
    throw new ApiError("network", "", "Server bilan aloqa yo'q");
  }
  let j;
  try { j = await res.json(); } catch (e) { throw new ApiError("error", "", "Server javobi noto'g'ri (" + res.status + ")"); }
  return answer(j, body.get("func"));
}

/** a multipart call that reports how much is sent: onProgress(sent, total) */
export function apiUpload(fn, form, onProgress, su = session.acting) {
  const body = multipart(fn, form, su);
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest();
    x.open("POST", "/ispmgr");
    x.responseType = "text";
    x.upload.addEventListener("progress", (e) => { if (e.lengthComputable && onProgress) onProgress(e.loaded, e.total); });
    x.addEventListener("error", () => reject(new ApiError("network", "", "Server bilan aloqa yo'q")));
    x.addEventListener("abort", () => reject(new ApiError("network", "", "Bekor qilindi")));
    x.addEventListener("load", () => {
      let j;
      try { j = JSON.parse(x.responseText); } catch (e) { reject(new ApiError("error", "", "Server javobi noto'g'ri (" + x.status + ")")); return; }
      try { resolve(answer(j, fn)); } catch (e) { reject(e); }
    });
    x.send(body);
  });
}

function answer(j, fn) {
  const doc = j.doc || {};
  if (doc.error) {
    const e = doc.error;
    const err = new ApiError(e.$type, e.$object, (e.msg && e.msg.$) || e.$type);
    if (err.type === "auth" && fn !== "auth" && session.id) { session.clear(); onExpired(); }
    throw err;
  }
  return doc;
}

// ---- reading answers
/** a scalar's value: {"$": "x"} → "x", {} → "" */
export const val = (x) => (x && typeof x === "object" ? (x.$ ?? "") : (x ?? ""));
/** a localised scalar's stable key */
export const orig = (x) => (x && typeof x === "object" && "$orig" in x ? x.$orig : val(x));
/** a list's rows */
export const rows = (doc) => (Array.isArray(doc.elem) ? doc.elem : doc.elem ? [doc.elem] : []);
/** a form's choice list */
export function slist(doc, name) {
  const l = (doc.slist || []).find((s) => s.$name === name);
  return l ? [].concat(l.val || []).map((o) => ({ key: o.$key, label: o.$ })) : [];
}
export const on = (x) => val(x) === "on";

/** what to tell a person about an error */
export function errText(e) {
  if (!(e instanceof ApiError)) return t(String(e && e.message ? e.message : e));
  if (e.type === "access") return t("Bu amalga ruxsat yo'q");
  if (e.type === "missed") return t("Topilmadi: " + e.message);
  if (e.type === "exists") return t("Allaqachon mavjud: " + e.message);
  return t(e.message);
}
