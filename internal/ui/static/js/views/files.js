// The file manager: the account's home as it sees it (/www/site.uz). Every job runs on
// the node as the account itself. Several items can be chosen (click, Ctrl/⌘ and Shift,
// the boxes, Ctrl+A); what can be done with them is in the bar above, in each row's menu
// and on a right click. Files dropped on the list are uploaded with their progress shown.
import { h, icon } from "../dom.js";
import { api, apiUpload, session, val, rows, errText } from "../api.js";
import { page, go } from "../shell.js";
import { confirm, toast, bytes, layer, menu, copyText } from "../ui.js";
import { t, lang } from "../i18n.js";

const join = (dir, name) => (dir === "/" ? "" : dir) + "/" + name;
const parent = (p) => p.replace(/\/[^/]+\/?$/, "") || "/";
const txt = (s) => document.createTextNode(s); // names as they are, never translated
/** replaceChildren without the parts left out (null would become the text "null") */
const put = (node, ...kids) => node.replaceChildren(...kids.flat(Infinity).filter((k) => k !== null && k !== undefined && k !== false));
const ARCHIVE = /\.(zip|tar|tar\.gz|tgz|tar\.bz2|tar\.xz)$/i;
const TEXT = /\.(php|phtml|html?|css|scss|less|js|mjs|cjs|ts|jsx|tsx|vue|json|txt|md|xml|ini|conf|cnf|env|htaccess|ya?ml|toml|py|rb|go|java|sh|bash|sql|csv|tsv|svg|log|twig|tpl|blade\.php|lock|gitignore|editorconfig)$|^\.?[a-z]+rc$|^\.(htaccess|htpasswd|env|user\.ini)$|^(readme|license|changelog|makefile|dockerfile)$/i;
const IMAGE = /\.(png|jpe?g|gif|webp|avif|bmp|ico|svg)$/i;
const MAX_PREVIEW = 8 << 20;

// what a name is: its icon and colour
const KINDS = [
  [IMAGE, "image", "#db2777", "Rasm"],
  [ARCHIVE, "archive", "#ea580c", "Arxiv"],
  [/\.(rar|7z|gz|bz2|xz)$/i, "archive", "#ea580c", "Arxiv"],
  [/\.(php|phtml|html?|css|scss|less|js|mjs|cjs|ts|jsx|tsx|vue|py|rb|go|java|sh|bash|twig|tpl)$/i, "code", "#7c3aed", "Kod"],
  [/\.(json|xml|ya?ml|toml|ini|conf|cnf|env|sql|csv|tsv|lock)$|^\.(htaccess|htpasswd|env|user\.ini)$/i, "fileText", "#0891b2", "Sozlama va ma'lumot"],
  [/\.(txt|md|log)$|^(readme|license|changelog)$/i, "fileText", "#64748b", "Matn"],
  [/\.(mp3|wav|ogg|flac|m4a)$/i, "music", "#059669", "Audio"],
  [/\.(mp4|webm|mkv|mov|avi)$/i, "video", "#dc2626", "Video"],
];
function kind(it) {
  if (it.type === "dir") return { icon: "folder", color: "#f59e0b", label: "Papka" };
  if (it.type === "link") return { icon: "link", color: "#0891b2", label: "Havola" };
  for (const [re, ic, color, label] of KINDS) if (re.test(it.name)) return { icon: ic, color, label };
  return { icon: "file", color: "#64748b", label: "Fayl" };
}
const badge = (it, size = 18) => h("span", { class: "fm-ico", style: "--c:" + kind(it).color }, icon(kind(it).icon, size));

/** "0644" → "rw-r--r--" */
function symbolic(mode) {
  const m = parseInt(mode, 8) || 0;
  return [6, 3, 0].map((s) => ((m >> s) & 4 ? "r" : "-") + ((m >> s) & 2 ? "w" : "-") + ((m >> s) & 1 ? "x" : "-")).join("");
}
/** the node's UTC time as the reader's local time */
function when(s) {
  const d = new Date(String(s).replace(" ", "T") + "Z");
  if (Number.isNaN(d.getTime())) return s;
  const sameYear = d.getFullYear() === new Date().getFullYear();
  const hm = String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0");
  if (lang === "uz") { // browsers write Uzbek months as "M12"
    const m = ["yan", "fev", "mar", "apr", "may", "iyn", "iyl", "avg", "sen", "okt", "noy", "dek"][d.getMonth()];
    return `${d.getDate()}-${m}${sameYear ? "" : " " + d.getFullYear()}, ${hm}`;
  }
  return d.toLocaleString(lang, { day: "numeric", month: "short", year: sameYear ? undefined : "numeric", hour: "2-digit", minute: "2-digit" });
}

// what stays from one folder to the next
const state = { sort: "name", dir: 1, view: localStorage.getItem("anvis.files.view") === "grid" ? "grid" : "list" };

// ---------------------------------------------------------------- the node's files
async function fetchFile(path) {
  const body = new URLSearchParams({ func: "file.download", out: "json", auth: session.id, path });
  if (session.acting) body.set("su", session.acting);
  const res = await fetch("/ispmgr", { method: "POST", body, credentials: "omit", cache: "no-store" });
  if ((res.headers.get("Content-Type") || "").includes("json")) {
    const j = await res.json(); throw new Error((j.doc && j.doc.error && j.doc.error.msg && j.doc.error.msg.$) || "Yuklab bo'lmadi");
  }
  return res.blob();
}

async function download(path) {
  try {
    const url = URL.createObjectURL(await fetchFile(path));
    const a = h("a", { href: url, download: path.split("/").pop() });
    document.body.append(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  } catch (e) { toast(errText(e), true); }
}

// ---------------------------------------------------------------- small dialogs
/** a question with one field; run(value) may throw to keep it open */
function ask(title, label, value, run, { hint, ok = "Saqlash", pick } = {}) {
  const err = h("div", { class: "err", role: "alert" });
  const inp = h("input", { class: "input", name: "v", value, required: true, spellcheck: "false", autocomplete: "off" });
  const btn = h("button", { class: "btn primary", type: "submit" }, ok);
  const form = h("form", { class: "dialog", role: "dialog", "aria-modal": "true", "aria-label": title },
    h("h2", {}, title),
    h("label", { class: "field" }, h("span", {}, label), inp, hint ? h("small", {}, hint) : null), err,
    h("div", { class: "row end" }, h("button", { class: "btn", type: "button", onclick: () => close() }, "Bekor qilish"), btn));
  const close = layer(form);
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    err.textContent = ""; btn.disabled = true; btn.classList.add("busy");
    try { await run(inp.value.trim()); close(); }
    catch (x) { err.textContent = errText(x); inp.focus(); }
    finally { btn.disabled = false; btn.classList.remove("busy"); }
  });
  inp.focus({ preventScroll: true });
  // the name without its extension is what people change
  const end = pick === "stem" && value.lastIndexOf(".") > 0 ? value.lastIndexOf(".") : value.length;
  inp.setSelectionRange(pick === "end" ? value.length : 0, end);
}

/** the permission boxes, in step with the number */
function chmodDialog(items, done) {
  const first = String(items[0].mode).replace(/^0(?=\d{3})/, "");
  const bits = [["Egasi", 6], ["Guruh", 3], ["Boshqalar", 0]];
  const kinds = [["O'qish", 4], ["Yozish", 2], ["Bajarish", 1]];
  const num = h("input", { class: "input mono", name: "mode", value: first, required: true, pattern: "[0-7]{3}", maxlength: 3, inputmode: "numeric",
    "aria-label": "Rejim (masalan 644)" });
  const boxes = [];
  const sym = h("code", { class: "fm-sym" });
  const fromNum = () => {
    const m = parseInt(num.value, 8);
    if (!/^[0-7]{3}$/.test(num.value)) return;
    boxes.forEach((b) => { b.checked = !!(m & b._bit); });
    sym.textContent = symbolic(num.value);
  };
  const fromBoxes = () => {
    const m = boxes.reduce((a, b) => a | (b.checked ? b._bit : 0), 0);
    num.value = m.toString(8).padStart(3, "0"); sym.textContent = symbolic(num.value);
  };
  const grid = h("table", { class: "perm-grid" },
    h("thead", {}, h("tr", {}, h("th", {}), kinds.map(([k]) => h("th", { scope: "col" }, k)))),
    h("tbody", {}, bits.map(([who, s]) => h("tr", {}, h("th", { scope: "row" }, who), kinds.map(([k, b]) => {
      const c = h("input", { type: "checkbox", "aria-label": who + ": " + k, onchange: fromBoxes });
      c._bit = b << s; boxes.push(c);
      return h("td", {}, h("label", { class: "perm-box" }, c, h("span", {})));
    })))));
  num.addEventListener("input", fromNum);
  const presets = h("div", { class: "chips" }, ["644", "755", "600", "700", "775"].map((m) =>
    h("button", { type: "button", class: "chip", onclick: () => { num.value = m; fromNum(); } }, txt(m))));
  const err = h("div", { class: "err", role: "alert" });
  const btn = h("button", { class: "btn primary", type: "submit" }, "Saqlash");
  const form = h("form", { class: "dialog wide", role: "dialog", "aria-modal": "true", "aria-label": "Huquqlar" },
    h("h2", {}, "Huquqlar"),
    h("p", { class: "muted" }, items.length === 1 ? txt(items[0].name) : `${items.length} ta element`),
    grid,
    h("div", { class: "row perm-num" }, h("label", { class: "field" }, h("span", {}, "Raqamda"), num), sym, h("div", { class: "grow" }), presets),
    h("small", { class: "muted" }, "Fayllar uchun odatda 644, papkalar uchun 755."), err,
    h("div", { class: "row end" }, h("button", { class: "btn", type: "button", onclick: () => close() }, "Bekor qilish"), btn));
  const close = layer(form);
  fromNum();
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    err.textContent = ""; btn.disabled = true; btn.classList.add("busy");
    try { await done(num.value); close(); }
    catch (x) { err.textContent = errText(x); }
    finally { btn.disabled = false; btn.classList.remove("busy"); }
  });
  num.focus({ preventScroll: true }); num.select();
}

// ---------------------------------------------------------------- the editor
const LANGS = [[/\.php$|\.phtml$/i, "PHP"], [/\.html?$/i, "HTML"], [/\.css$/i, "CSS"], [/\.(m|c)?js$/i, "JavaScript"],
  [/\.json$/i, "JSON"], [/\.ya?ml$/i, "YAML"], [/\.py$/i, "Python"], [/\.sql$/i, "SQL"], [/\.md$/i, "Markdown"], [/\.xml$|\.svg$/i, "XML"],
  [/\.sh$/i, "Shell"], [/htaccess$/i, "Apache"]];

async function editFile(path, onSaved) {
  const d = await api("file.edit", { path });
  const original = val(d.content);
  const name = path.split("/").pop();
  let saved = original;
  const area = h("textarea", { class: "ed-text", name: "content", spellcheck: "false", wrap: "off", autocapitalize: "off",
    "aria-label": "Matn", "data-tabs": "" });
  area.value = original;
  const gutter = h("pre", { class: "ed-lines", "aria-hidden": "true" });
  const pos = h("span", {});
  const count = h("span", {});
  const dirty = h("span", { class: "tag amber ed-dirty", hidden: true }, h("i", {}), "Saqlanmagan");
  const saveBtn = h("button", { class: "btn primary", type: "button", title: "Ctrl+S" }, icon("save", 16), "Saqlash");
  let lines = 0;
  const sync = () => {
    const n = area.value.split("\n").length;
    if (n !== lines) { lines = n; gutter.textContent = Array.from({ length: n }, (_, i) => i + 1).join("\n"); }
    count.textContent = t(`${n} qator`) + " · " + bytes(new Blob([area.value]).size);
    dirty.hidden = area.value === saved;
  };
  const caret = () => {
    const before = area.value.slice(0, area.selectionStart).split("\n");
    pos.textContent = t(`Qator ${before.length}, ustun ${before[before.length - 1].length + 1}`);
  };
  const save = async () => {
    saveBtn.disabled = true; saveBtn.classList.add("busy");
    try {
      const content = area.value;
      await api("file.save", { path, content });
      saved = content; sync(); toast("Saqlandi"); onSaved && onSaved();
    } catch (e) { toast(errText(e), true); }
    finally { saveBtn.disabled = false; saveBtn.classList.remove("busy"); }
  };
  saveBtn.addEventListener("click", save);
  area.addEventListener("input", sync);
  area.addEventListener("scroll", () => { gutter.style.transform = `translateY(${-area.scrollTop}px)`; });
  ["keyup", "click", "select"].forEach((e) => area.addEventListener(e, caret));
  const panel = h("section", { class: "editor-pane", role: "dialog", "aria-modal": "true", "aria-label": name },
    h("header", {}, badge({ name, type: "file" }, 18),
      h("div", { class: "ed-title" }, h("b", {}, txt(name)), h("small", { class: "mono" }, txt(path))), dirty,
      h("div", { class: "grow" }), saveBtn,
      h("button", { class: "icon-btn", type: "button", "aria-label": "Yopish", onclick: () => close.ask() }, icon("x"))),
    h("div", { class: "ed-body" }, h("div", { class: "ed-gutter" }, gutter), area),
    h("footer", {}, pos, count, h("span", {}, (LANGS.find(([re]) => re.test(name)) || [0, "Matn"])[1]), h("span", {}, "UTF-8"),
      h("div", { class: "grow" }), h("span", { class: "hide-sm" }, h("kbd", {}, "Ctrl+S"), " — saqlash")));
  const close = layer(panel, null, async () => area.value === saved ||
    confirm({ title: "Saqlanmagan o'zgarishlar", text: "O'zgarishlar saqlanmagan. Ularsiz yopilsinmi?", ok: "Saqlamasdan yopish" }));
  panel.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") { e.preventDefault(); save(); }
    else if (e.key === "Tab" && e.target === area && !e.ctrlKey && !e.altKey) { // Tab indents; Escape then Tab leaves
      e.preventDefault();
      const { selectionStart: a, selectionEnd: b } = area;
      area.setRangeText(e.shiftKey ? "" : "    ", a, b, "end"); sync();
    }
  });
  sync(); caret();
  area.focus({ preventScroll: true });
  area.setSelectionRange(0, 0);
}

// ---------------------------------------------------------------- pictures
async function preview(path, size) {
  if (size > MAX_PREVIEW) { toast("Rasm ko'rish uchun juda katta: yuklab oling", true); return; }
  const ext = (path.match(/\.([a-z0-9]+)$/i) || [0, ""])[1].toLowerCase();
  const type = { svg: "image/svg+xml", jpg: "image/jpeg", ico: "image/x-icon" }[ext] || "image/" + ext;
  const blob = new Blob([await fetchFile(path)], { type }); // the node's answer has no type an image needs
  const url = await new Promise((ok, bad) => { const r = new FileReader(); r.onload = () => ok(r.result); r.onerror = bad; r.readAsDataURL(blob); });
  const info = h("span", { class: "muted small" }, bytes(blob.size));
  const img = h("img", { src: url, alt: path.split("/").pop() });
  img.addEventListener("load", () => { info.textContent = `${img.naturalWidth} × ${img.naturalHeight} · ${bytes(blob.size)}`; });
  const box = h("div", { class: "dialog preview", role: "dialog", "aria-modal": "true", "aria-label": path.split("/").pop() },
    h("div", { class: "row" }, h("b", { class: "grow" }, txt(path.split("/").pop())), info,
      h("button", { class: "icon-btn", type: "button", "aria-label": "Yopish", onclick: () => close() }, icon("x"))),
    h("div", { class: "preview-img" }, img),
    h("div", { class: "row end" }, h("button", { class: "btn", type: "button", onclick: () => download(path) }, icon("download", 16), "Yuklab olish")));
  const close = layer(box);
  box.querySelector("button").focus({ preventScroll: true });
}

// ---------------------------------------------------------------- uploads
function uploadPanel() {
  let box = document.querySelector(".uploads");
  if (!box) {
    box = h("section", { class: "uploads", "aria-label": "Yuklanmoqda", role: "status" },
      h("header", {}, icon("upload", 16), h("b", { class: "grow" }, "Yuklanmoqda"),
        h("button", { class: "icon-btn", type: "button", "aria-label": "Yopish", onclick: () => box.remove() }, icon("x", 16))),
      h("ul", {}));
    document.body.append(box);
  }
  return box;
}

async function uploadFiles(dir, files, existing, done) {
  files = [...files].filter((f) => f && f.name);
  if (!files.length) return;
  const clash = files.filter((f) => existing.has(f.name));
  if (clash.length && !(await confirm({ title: "Almashtirilsinmi?", ok: "Almashtirish",
    text: clash.length === 1 ? t(`«${clash[0].name}» shu papkada bor. Yangisi bilan almashtiriladi.`)
      : t(`${clash.length} ta fayl shu papkada bor. Yangilari bilan almashtiriladi.`) }))) return;
  const box = uploadPanel();
  const list = box.querySelector("ul");
  const jobs = files.map((f) => {
    const bar = h("b", {});
    const st = h("small", { class: "muted" }, "Navbatda");
    const li = h("li", {}, badge({ name: f.name, type: "file" }, 15),
      h("div", { class: "grow" }, h("div", { class: "row between" }, h("span", { class: "up-name" }, txt(f.name)), st),
        h("div", { class: "bar up-bar" }, bar)));
    list.append(li);
    return { f, bar, st, li };
  });
  let ok = 0;
  for (const j of jobs) {
    j.st.textContent = "0%";
    const fd = new FormData();
    fd.set("path", dir); fd.set("name", j.f.name); fd.set("file", j.f, j.f.name); // the fields first, then the file
    try {
      await apiUpload("file.upload", fd, (sent, total) => {
        const p = total ? sent / total : 0;
        j.bar.style.transform = `scaleX(${Math.max(p, 0.02)})`;
        j.st.textContent = Math.floor(p * 100) + "%";
      });
      j.bar.style.transform = "scaleX(1)"; j.li.classList.add("done"); j.st.replaceChildren(icon("check", 14)); ok++;
    } catch (e) {
      j.li.classList.add("bad"); j.st.textContent = errText(e);
    }
  }
  if (ok) toast(ok === 1 && jobs.length === 1 ? t("Yuklandi: " + jobs[0].f.name) : t(`${ok} ta fayl yuklandi`));
  setTimeout(() => { if (!list.querySelector("li.bad")) box.remove(); }, 2500);
  done();
}

// ---------------------------------------------------------------- the page
async function render(el, ctx) {
  const path = ctx.params.get("path") || "/";
  let items = [], shown = [], truncated = false;
  const sel = new Set(); // names
  let anchor = -1, query = "";

  const load = async () => {
    const doc = await api("file", { path });
    items = rows(doc).map((r) => ({ name: val(r.name), type: val(r.type), size: +val(r.size) || 0, mode: val(r.mode), mtime: val(r.mtime), target: val(r.target) }));
    truncated = val(doc.truncated) === "on";
    for (const n of [...sel]) if (!items.some((i) => i.name === n)) sel.delete(n);
  };
  const reload = async () => { try { await load(); draw(); } catch (e) { toast(errText(e), true); } };
  await load();

  const chosen = () => shown.filter((i) => sel.has(i.name));
  const full = (i) => join(path, i.name);
  const names = () => new Set(items.map((i) => i.name));

  // a free name for a copy in the same folder: "a-copy.txt", "a-copy-2.txt"
  const freeName = (n, taken) => {
    const dot = n.lastIndexOf("."), stem = dot > 0 ? n.slice(0, dot) : n, ext = dot > 0 ? n.slice(dot) : "";
    for (let k = 1; ; k++) { const c = stem + "-copy" + (k > 1 ? "-" + k : "") + ext; if (!taken.has(c)) return c; }
  };
  const target = (v) => (v.startsWith("/") ? v : join(path, v)).replace(/\/+$/, "") || "/";

  const open = (it) => {
    if (it.type === "dir") return go("files", { path: full(it) });
    if (it.type === "link") return toast(`Havola: ${it.target}`);
    if (IMAGE.test(it.name)) return preview(full(it), it.size).catch((e) => toast(errText(e), true));
    if (TEXT.test(it.name)) return editFile(full(it), reload).catch((e) => toast(errText(e), true));
    return download(full(it));
  };

  const newFile = () => ask("Yangi fayl", "Fayl nomi", "", async (n) => {
    if (!n) throw new Error("Nom kiriting");
    await api("file.new", { path: target(n) });
    toast("Fayl yaratildi"); await reload();
    if (TEXT.test(n.split("/").pop()) || !n.includes(".")) editFile(target(n), reload).catch((e) => toast(errText(e), true));
  }, { ok: "Yaratish", hint: "Masalan: index.php, .htaccess, style.css" });
  const newFolder = () => ask("Yangi papka", "Papka nomi", "", async (n) => {
    if (!n) throw new Error("Nom kiriting");
    await api("file.mkdir", { path: target(n) });
    toast("Papka yaratildi"); await reload();
  }, { ok: "Yaratish" });
  const picker = h("input", { type: "file", multiple: true, hidden: true, onchange: () => {
    const f = [...picker.files]; picker.value = "";
    uploadFiles(path, f, names(), reload);
  } });
  const pickFiles = () => picker.click();

  /** what can be done with these items */
  function actions(list) {
    const one = list.length === 1 ? list[0] : null;
    const files = list.filter((i) => i.type === "file");
    return [
      one && { label: "Ochish", icon: one.type === "dir" ? "folder" : IMAGE.test(one.name) ? "eye" : TEXT.test(one.name) ? "edit" : "external",
        run: () => open(one), hint: "Enter" },
      one && one.type === "file" && IMAGE.test(one.name) && TEXT.test(one.name) &&
        { label: "Tahrirlash", icon: "code", run: () => editFile(full(one), reload) },
      files.length && files.length === list.length ? { label: "Yuklab olish", icon: "download", run: async () => { for (const f of files) await download(full(f)); } } : null,
      "-",
      one && { label: "Nomini o'zgartirish", icon: "edit", hint: "F2", run: () => rename(one) },
      { label: "Nusxa olish", icon: "copy", run: () => copyMove(list, false) },
      { label: "Ko'chirish", icon: "move", run: () => copyMove(list, true) },
      list.every((i) => i.type !== "link") && { label: "Huquqlar", icon: "lock",
        run: () => chmodDialog(list, async (m) => { for (const i of list) await api("file.chmod", { path: full(i), mode: m }); toast("Huquqlar o'zgartirildi"); await reload(); }) },
      "-",
      { label: "ZIP arxivlash", icon: "archive", run: () => ask("ZIP arxiv", "Arxiv nomi",
        (one ? one.name.replace(/\.[^.]+$/, "") || one.name : "arxiv") + ".zip",
        async (to) => { await api("file.zip", { path: list.map(full), to: target(to) }); toast("Arxivlandi"); await reload(); },
        { ok: "Arxivlash", pick: "stem" }) },
      one && ARCHIVE.test(one.name) && { label: "Arxivdan chiqarish", icon: "archive", run: () => ask("Arxivni ochish", "Qaysi papkaga", path,
        async (to) => { await api("file.extract", { path: full(one), to: target(to) }); toast("Arxiv ochildi"); await reload(); },
        { ok: "Chiqarish", hint: "Mavjud fayllar almashtirilmaydi.", pick: "end" }) },
      one && { label: "Yo'lni nusxalash", icon: "link", run: () => copyText(full(one), t("Yo'l nusxalandi")) },
      "-",
      { label: "O'chirish", icon: "trash", danger: true, hint: "Del", run: () => remove(list) },
    ].filter((a) => a);
  }
  const rename = (it) => ask("Nomini o'zgartirish", "Yangi nom", it.name, async (to) => {
    if (!to || to === it.name) return;
    await api("file.rename", { from: full(it), to: target(to) }); toast("Nomi o'zgartirildi");
    sel.clear(); sel.add(to.split("/").pop()); await reload();
  }, { pick: it.type === "dir" ? "end" : "stem" });
  const copyMove = (list, move) => ask(move ? "Ko'chirish" : "Nusxa olish", "Qaysi papkaga", path, async (dest) => {
    const to = target(dest || "/");
    if (move && to === path) throw new Error("Boshqa papkani tanlang");
    const taken = to === path ? names() : new Set();
    for (const i of list) {
      const name = !move && to === path ? freeName(i.name, taken) : i.name;
      taken.add(name);
      await api(move ? "file.rename" : "file.copy", { from: full(i), to: join(to, name) });
    }
    toast(move ? "Ko'chirildi" : "Nusxa olindi"); sel.clear(); await reload();
  }, { ok: move ? "Ko'chirish" : "Nusxa olish", hint: "Papka yo'li, masalan /www/site.uz", pick: "end" });
  const remove = async (list) => {
    if (!list.length) return;
    const text = list.length === 1 ? t(`${full(list[0])} butunlay o'chiriladi.`) : t(`${list.length} ta element butunlay o'chiriladi.`);
    if (!(await confirm({ title: "O'chirish", ok: "O'chirish", text }))) return;
    try {
      await api("file.delete", { path: list.map(full) });
      toast("O'chirildi"); sel.clear(); await reload();
    } catch (e) { toast(errText(e), true); }
  };

  // ---- the parts of the page
  const crumbs = () => {
    const parts = path.split("/").filter(Boolean);
    return h("nav", { class: "crumbs-path", "aria-label": "Joriy papka" },
      h("a", { href: "#/files?path=/", title: "Uy papkasi" }, icon("home", 15), h("span", { class: "hide-sm" }, "Uy")),
      parts.map((p, i) => [h("span", { class: "sep", "aria-hidden": "true" }, icon("chevron", 13)),
        h("a", { href: "#/files?path=" + encodeURIComponent("/" + parts.slice(0, i + 1).join("/")),
          "aria-current": i === parts.length - 1 ? "page" : false }, txt(p))]));
  };
  const search = h("input", { class: "input search", type: "search", placeholder: "Shu papkada qidirish…", "aria-label": "Qidirish",
    oninput: () => { query = search.value.trim().toLowerCase(); draw(); } });
  const viewBtn = (v, ic, label) => h("button", { type: "button", class: "seg-btn", "data-view": v, "aria-pressed": String(state.view === v), title: label, "aria-label": label,
    onclick: () => {
      state.view = v; localStorage.setItem("anvis.files.view", v);
      bar.querySelectorAll(".seg-btn").forEach((b) => b.setAttribute("aria-pressed", String(b.dataset.view === v))); draw();
    } }, icon(ic, 16));
  const bar = h("div", { class: "fm-top" }, crumbs(), h("div", { class: "grow" }),
    h("div", { class: "search-wrap" }, icon("search", 16), search),
    h("div", { class: "seg", role: "group", "aria-label": "Ko'rinish" }, viewBtn("list", "rows", "Ro'yxat"), viewBtn("grid", "grid", "Katakchalar")));
  const toolbar = h("div", { class: "toolbar fm-tools" });
  const body = h("div", { class: "fm-body" });
  const foot = h("div", { class: "fm-foot" });
  const drop = h("div", { class: "fm-drop", "aria-hidden": "true" }, h("div", {}, icon("upload", 34), h("b", {}, "Fayllarni shu yerga tashlang"),
    h("small", {}, txt(path)), h("small", {}, "Har biri 2 GB gacha")));
  const fm = h("section", { class: "box fm", tabindex: "-1" }, bar, toolbar, body, foot, drop, picker);

  const btn = (label, ic, run, cls = "") => h("button", { class: "btn " + cls, type: "button", onclick: () => Promise.resolve().then(run).catch((e) => toast(errText(e), true)) },
    ic ? icon(ic, 16) : null, label);
  function drawTools() {
    const list = chosen();
    if (list.length) {
      const acts = actions(list).filter((a) => a !== "-");
      const main = acts.filter((a) => ["Ochish", "Yuklab olish", "Nusxa olish", "Ko'chirish", "O'chirish"].includes(a.label));
      const rest = acts.filter((a) => !main.includes(a));
      const moreBtn = h("button", { class: "btn", type: "button", "aria-label": "Boshqa amallar", "aria-haspopup": "menu",
        onclick: () => menu(moreBtn, rest) }, icon("more", 16), h("span", { class: "hide-sm" }, "Yana"));
      toolbar.classList.add("selecting");
      put(toolbar, 
        h("button", { class: "icon-btn", type: "button", "aria-label": "Tanlovni bekor qilish", title: "Tanlovni bekor qilish (Esc)", onclick: () => { sel.clear(); draw(); } }, icon("x", 18)),
        h("b", { class: "sel-count" }, `${list.length} ta tanlandi`),
        h("div", { class: "sep-v" }),
        main.map((a) => btn(a.label, a.icon, a.run, a.danger ? "danger" : "")), rest.length ? moreBtn : null);
      return;
    }
    toolbar.classList.remove("selecting");
    const newBtn = h("button", { class: "btn", type: "button", "aria-haspopup": "menu", onclick: () => menu(newBtn, [
      { label: "Yangi fayl", icon: "filePlus", run: newFile }, { label: "Yangi papka", icon: "folderPlus", run: newFolder }]) },
    icon("plus", 16), "Yangi");
    put(toolbar, 
      h("button", { class: "icon-btn", type: "button", "aria-label": "Yuqoriga", title: "Yuqoriga (Backspace)", disabled: path === "/",
        onclick: () => go("files", { path: parent(path) }) }, icon("up", 18)),
      h("button", { class: "icon-btn", type: "button", "aria-label": "Yangilash", title: "Yangilash", onclick: reload }, icon("refresh", 17)),
      h("div", { class: "sep-v" }),
      btn("Yuklash", "upload", pickFiles, "primary"), newBtn,
      btn("Yangi fayl", "filePlus", newFile, "hide-sm"), btn("Yangi papka", "folderPlus", newFolder, "hide-sm"),
      h("div", { class: "grow" }),
      truncated ? h("span", { class: "warn small" }, "Faqat birinchi 10 000 tasi ko'rsatildi") : null);
  }

  // choosing: a click, Ctrl/⌘ to add, Shift for a run
  function choose(i, e) {
    const it = shown[i];
    if (e && e.shiftKey && anchor >= 0) {
      if (!(e.ctrlKey || e.metaKey)) sel.clear();
      const [a, b] = anchor < i ? [anchor, i] : [i, anchor];
      for (let k = a; k <= b; k++) sel.add(shown[k].name);
    } else if (e && (e.ctrlKey || e.metaKey)) {
      sel.has(it.name) ? sel.delete(it.name) : sel.add(it.name); anchor = i;
    } else { sel.clear(); sel.add(it.name); anchor = i; }
    refresh();
  }
  const toggle = (i) => { const n = shown[i].name; sel.has(n) ? sel.delete(n) : sel.add(n); anchor = i; refresh(); };
  // the marks without building the list again
  function refresh() {
    body.querySelectorAll("[data-i]").forEach((r) => {
      const on = sel.has(shown[+r.dataset.i].name);
      r.classList.toggle("sel", on); r.setAttribute("aria-selected", String(on));
      const c = r.querySelector("input[type=checkbox]"); if (c) c.checked = on;
    });
    const all = body.querySelector(".fm-all");
    if (all) { const n = chosen().length; all.checked = n > 0 && n === shown.length; all.indeterminate = n > 0 && n < shown.length; }
    drawTools(); drawFoot();
  }
  function drawFoot() {
    const dirs = shown.filter((i) => i.type === "dir").length, files = shown.length - dirs;
    const size = shown.reduce((a, i) => a + (i.type === "file" ? i.size : 0), 0);
    const c = chosen();
    put(foot, 
      h("span", {}, t(`${dirs} ta papka, ${files} ta fayl`) + (files ? " · " + bytes(size) : "")),
      c.length ? h("span", {}, t(`${c.length} ta tanlandi`) + " · " + bytes(c.reduce((a, i) => a + (i.type === "file" ? i.size : 0), 0))) : null,
      h("span", { class: "grow" }),
      h("span", { class: "hide-sm muted" }, "Ikki marta bosing — ochish · O'ng tugma — amallar · Fayllarni sudrab tashlang"));
  }
  const sorters = {
    name: (a, b) => a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: "base" }),
    size: (a, b) => a.size - b.size,
    mtime: (a, b) => a.mtime.localeCompare(b.mtime),
    kind: (a, b) => t(kind(a).label).localeCompare(t(kind(b).label)),
  };
  function draw() {
    shown = items.filter((i) => !query || i.name.toLowerCase().includes(query))
      .sort((a, b) => ((a.type === "dir" ? 0 : 1) - (b.type === "dir" ? 0 : 1)) || state.dir * sorters[state.sort](a, b) || sorters.name(a, b));
    anchor = Math.min(anchor, shown.length - 1);
    drawTools(); drawFoot();
    if (!shown.length) {
      body.replaceChildren(items.length
        ? h("div", { class: "fm-empty" }, h("div", { class: "empty-art" }, icon("search", 26)), h("h3", {}, "Hech narsa topilmadi"),
          h("p", { class: "muted" }, "Boshqa nom bilan qidirib ko'ring."))
        : h("div", { class: "fm-empty" }, h("div", { class: "empty-art fm-empty-art" }, icon("folder", 30)), h("h3", {}, "Papka bo'sh"),
          h("p", { class: "muted" }, "Fayllarni shu yerga sudrab tashlang yoki yangisini yarating."),
          h("div", { class: "row center" }, btn("Yuklash", "upload", pickFiles, "primary"), btn("Yangi fayl", "filePlus", newFile), btn("Yangi papka", "folderPlus", newFolder))));
      return;
    }
    body.replaceChildren(state.view === "grid" ? grid() : table());
  }
  const head = (label, key, cls = "") => {
    const th = h("th", { scope: "col", class: (key ? "sortable " : "") + cls }, label);
    if (key) {
      if (state.sort === key) th.setAttribute("aria-sort", state.dir > 0 ? "ascending" : "descending");
      th.tabIndex = 0;
      const go2 = () => { state.dir = state.sort === key ? -state.dir : 1; state.sort = key; draw(); };
      th.addEventListener("click", go2);
      th.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); go2(); } });
    }
    return th;
  };
  function wire(node, i) {
    const it = shown[i];
    node.dataset.i = i;
    node.tabIndex = 0;
    node.setAttribute("aria-selected", String(sel.has(it.name)));
    if (sel.has(it.name)) node.classList.add("sel");
    node.addEventListener("click", (e) => {
      if (e.target.closest(".fm-check, .fm-more")) return;
      choose(i, e);
    });
    node.addEventListener("dblclick", (e) => { if (!e.target.closest(".fm-check, .fm-more")) open(it); });
    node.addEventListener("contextmenu", (e) => {
      e.preventDefault();
      if (!sel.has(it.name)) choose(i);
      menu({ x: e.clientX, y: e.clientY }, actions(chosen()));
    });
  }
  const moreBtn = (i) => {
    const b = h("button", { class: "icon-btn fm-more", type: "button", "aria-label": "Amallar", "aria-haspopup": "menu",
      onclick: () => { if (!sel.has(shown[i].name)) choose(i); menu(b, actions(chosen())); } }, icon("more", 18));
    return b;
  };
  const check = (i) => h("label", { class: "fm-check", title: "Tanlash" },
    h("input", { type: "checkbox", "aria-label": "Tanlash", checked: sel.has(shown[i].name), onchange: () => toggle(i) }), h("span", {}));
  function table() {
    const all = h("input", { type: "checkbox", class: "fm-all", "aria-label": "Hammasini tanlash", onchange: () => {
      if (all.checked) shown.forEach((i) => sel.add(i.name)); else sel.clear(); refresh(); } });
    const n = chosen().length;
    all.checked = n > 0 && n === shown.length; all.indeterminate = n > 0 && n < shown.length;
    return h("div", { class: "scroll" }, h("table", { class: "fm-table", "aria-label": "Fayllar", "aria-multiselectable": "true" },
      h("thead", {}, h("tr", {}, h("th", { class: "fm-c" }, h("label", { class: "fm-check" }, all, h("span", {}))),
        head("Nomi", "name"), head("Hajmi", "size", "num"), head("Turi", "kind", "hide-sm"), head("O'zgargan", "mtime", "hide-sm"),
        head("Huquqlar", null, "hide-sm"), h("th", { class: "fm-c", "aria-label": "Amallar" }))),
      h("tbody", {}, shown.map((it, i) => {
        const k = kind(it);
        const tr = h("tr", { style: "animation-delay:" + Math.min(i * 12, 200) + "ms" },
          h("td", { class: "fm-c" }, check(i)),
          h("td", {}, h("span", { class: "fname" }, badge(it), h("span", { class: "fm-name" }, txt(it.name)),
            it.target ? h("small", { class: "muted mono" }, txt(" → " + it.target)) : null)),
          h("td", { class: "num muted" }, it.type === "dir" ? "—" : bytes(it.size)),
          h("td", { class: "hide-sm muted" }, k.label),
          h("td", { class: "hide-sm muted nowrap" }, txt(when(it.mtime))),
          h("td", { class: "hide-sm" }, h("code", { class: "fm-mode", title: symbolic(it.mode) }, txt(symbolic(it.mode))),
            h("small", { class: "muted mono" }, txt(" " + String(it.mode).replace(/^0(?=\d{3})/, "")))),
          h("td", { class: "fm-c" }, moreBtn(i)));
        wire(tr, i);
        return tr;
      }))));
  }
  function grid() {
    return h("div", { class: "fm-grid", role: "listbox", "aria-label": "Fayllar", "aria-multiselectable": "true" }, shown.map((it, i) => {
      const tile = h("div", { class: "fm-tile", role: "option", style: "animation-delay:" + Math.min(i * 12, 200) + "ms" },
        check(i), moreBtn(i), h("span", { class: "fm-big", style: "--c:" + kind(it).color }, icon(kind(it).icon, 34)),
        h("span", { class: "fm-name", title: it.name }, txt(it.name)),
        h("small", { class: "muted" }, it.type === "dir" ? kind(it).label : bytes(it.size)));
      wire(tile, i);
      return tile;
    }));
  }

  // ---- keys: on the list, never while typing in a field
  fm.addEventListener("keydown", (e) => {
    if (e.target.closest("input, textarea, select") && e.target.type !== "checkbox") return;
    const node = e.target.closest("[data-i]");
    const i = node ? +node.dataset.i : -1;
    const at = (k) => { const n = body.querySelector(`[data-i="${k}"]`); if (n) n.focus(); return n; };
    const step = state.view === "grid" ? Math.max(1, Math.round(body.clientWidth / 150)) : 1;
    const mod = e.ctrlKey || e.metaKey;
    if (mod && e.key.toLowerCase() === "a") { e.preventDefault(); shown.forEach((x) => sel.add(x.name)); refresh(); }
    else if (e.key === "Escape" && sel.size) { e.preventDefault(); sel.clear(); refresh(); }
    else if (e.key === "Delete" && chosen().length) { e.preventDefault(); remove(chosen()); }
    else if (e.key === "F2" && chosen().length === 1) { e.preventDefault(); rename(chosen()[0]); }
    else if (e.key === "Backspace" && path !== "/") { e.preventDefault(); go("files", { path: parent(path) }); }
    else if (i < 0) return;
    else if (e.key === "Enter") { e.preventDefault(); open(shown[i]); }
    else if (e.key === " ") { e.preventDefault(); toggle(i); }
    else if (["ArrowDown", "ArrowUp", "ArrowRight", "ArrowLeft"].includes(e.key)) {
      const d = { ArrowDown: step, ArrowUp: -step, ArrowRight: state.view === "grid" ? 1 : 0, ArrowLeft: state.view === "grid" ? -1 : 0 }[e.key];
      if (!d) return;
      e.preventDefault();
      const k = Math.max(0, Math.min(shown.length - 1, i + d));
      if (at(k) && e.shiftKey) choose(k, { shiftKey: true });
    }
  });

  // ---- dropped files
  let depth = 0;
  const hasFiles = (e) => e.dataTransfer && [...e.dataTransfer.types].includes("Files");
  fm.addEventListener("dragenter", (e) => { if (!hasFiles(e)) return; e.preventDefault(); depth++; fm.classList.add("dragging"); });
  fm.addEventListener("dragover", (e) => { if (hasFiles(e)) { e.preventDefault(); e.dataTransfer.dropEffect = "copy"; } });
  fm.addEventListener("dragleave", () => { if (--depth <= 0) { depth = 0; fm.classList.remove("dragging"); } });
  fm.addEventListener("drop", (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault(); depth = 0; fm.classList.remove("dragging");
    const entries = [...(e.dataTransfer.items || [])].map((x) => (x.webkitGetAsEntry ? x.webkitGetAsEntry() : null));
    if (entries.some((x) => x && x.isDirectory)) toast("Papkalarni yuklab bo'lmaydi: avval ZIP qiling, keyin bu yerda oching", true);
    const files = [...e.dataTransfer.files].filter((f, k) => !(entries[k] && entries[k].isDirectory));
    uploadFiles(path, files, names(), reload);
  });

  draw();
  el.append(fm);
}

page("files", { title: "Fayllar", icon: "folder", group: "services", color: "#16a34a", when: () => session.hostingView(), render });
