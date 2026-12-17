// The file manager: the account's home as it sees it (/www/site.uz). Every job runs on
// the node as the account itself.
import { h, icon } from "../dom.js";
import { api, apiForm, session, val, rows, errText } from "../api.js";
import { page, go } from "../shell.js";
import { list, drawer, confirm, input, textarea, toast, bytes, act } from "../ui.js";

const join = (dir, name) => (dir === "/" ? "" : dir) + "/" + name;
const parent = (p) => p.replace(/\/[^/]+\/?$/, "") || "/";
const ARCHIVE = /\.(zip|tar|tar\.gz|tgz|tar\.bz2|tar\.xz)$/i;
const TEXT = /\.(php|html?|css|js|mjs|json|txt|md|xml|ini|conf|env|htaccess|ya?ml|py|sh|sql|csv|svg|log|twig|tpl)$|^\.?[a-z]+rc$|^\.htaccess$/i;

function crumbs(path) {
  const parts = path.split("/").filter(Boolean);
  return h("nav", { class: "crumbs-path", "aria-label": "Joriy papka" },
    h("a", { href: "#/files?path=/" }, icon("home", 14), "uy"),
    parts.map((p, i) => [h("span", { class: "sep" }, "/"),
      h("a", { href: "#/files?path=" + encodeURIComponent("/" + parts.slice(0, i + 1).join("/")) }, p)]));
}

async function download(path) {
  try {
    const body = new URLSearchParams({ func: "file.download", out: "json", auth: session.id, path });
    if (session.acting) body.set("su", session.acting);
    const res = await fetch("/ispmgr", { method: "POST", body, credentials: "omit", cache: "no-store" });
    if ((res.headers.get("Content-Type") || "").includes("json")) {
      const j = await res.json(); throw new Error((j.doc && j.doc.error && j.doc.error.msg && j.doc.error.msg.$) || "Yuklab bo'lmadi");
    }
    const url = URL.createObjectURL(await res.blob());
    const a = h("a", { href: url, download: path.split("/").pop() });
    document.body.append(a); a.click(); a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
  } catch (e) { toast(errText(e), true); }
}

async function editFile(path) {
  const d = await api("file.edit", { path });
  drawer("Tahrirlash: " + path, [textarea("Matn", "content", { value: val(d.content), rows: 24, class: "input mono editor" })],
    { wide: true, onSubmit: async (fd) => { await api("file.save", { path, content: fd.get("content") }); toast("Saqlandi"); } });
}

function ask(title, label, value, run, hint) {
  drawer(title, [input(label, "v", { value, required: true, spellcheck: "false" }, hint)], { onSubmit: async (fd) => run(String(fd.get("v")).trim()) });
}

function upload(dir, redraw) {
  const inp = h("input", { type: "file", name: "file", class: "input", required: true });
  drawer("Fayl yuklash", [h("p", { class: "muted" }, "Papka: ", h("b", { class: "mono" }, dir)), inp,
    h("small", { class: "muted" }, "2 GB gacha. Shu nomli fayl bo'lsa, almashtiriladi.")], { submit: "Yuklash", onSubmit: async () => {
    const f = inp.files[0];
    if (!f) throw new Error("Fayl tanlang");
    const fd = new FormData();
    fd.set("path", dir); fd.set("name", f.name); fd.set("file", f, f.name); // the fields first, then the file
    await apiForm("file.upload", fd);
    toast("Yuklandi: " + f.name); redraw();
  } });
}

async function render(el, ctx) {
  const path = ctx.params.get("path") || "/";
  const doc = await api("file", { path });
  const redraw = ctx.redraw;
  const open = (r) => {
    const p = join(path, val(r.name));
    if (val(r.type) === "dir") go("files", { path: p });
    else if (TEXT.test(val(r.name))) editFile(p).catch((e) => toast(errText(e), true));
    else download(p);
  };
  const items = rows(doc).sort((a, b) => (val(a.type) === "dir" ? 0 : 1) - (val(b.type) === "dir" ? 0 : 1) || val(a.name).localeCompare(val(b.name)));
  el.append(h("div", { class: "row between files-head" }, crumbs(path),
    val(doc.truncated) === "on" ? h("span", { class: "warn small" }, "Faqat birinchi 10 000 tasi ko'rsatildi") : null));
  el.append(list({ title: null, rows: items, onOpen: open,
    emptyState: "Papka bo'sh",
    columns: [
      { label: "Nomi", key: "name", cell: (r) => h("span", { class: "fname" },
        icon(val(r.type) === "dir" ? "folder" : val(r.type) === "link" ? "link" : "file", 16), h("span", {}, val(r.name)),
        val(r.target) ? h("small", { class: "muted mono" }, " → " + val(r.target)) : null) },
      { label: "Hajmi", text: (r) => (val(r.type) === "dir" ? "" : val(r.size)), cell: (r) => (val(r.type) === "dir" ? "—" : bytes(+val(r.size))) },
      { label: "Huquqlar", key: "mode", mono: true, hideSmall: true },
      { label: "O'zgargan", key: "mtime", mono: true, hideSmall: true },
    ],
    actions: [
      ...(path !== "/" ? [{ label: "Yuqoriga", icon: "up", run: () => go("files", { path: parent(path) }) }] : []),
      { label: "Yuklash", icon: "upload", primary: true, run: () => upload(path, redraw) },
      { label: "Yangi papka", icon: "plus", run: () => ask("Yangi papka", "Nomi", "", async (n) => {
        await api("file.mkdir", { path: join(path, n) }); toast("Papka yaratildi"); redraw(); }) },
      { label: "Ochish", needs: () => true, run: open },
      { label: "Yuklab olish", icon: "download", needs: (r) => val(r.type) === "file", run: (r) => download(join(path, val(r.name))) },
      { label: "Nomini o'zgartirish", needs: () => true, run: (r) => ask("Nomini o'zgartirish", "Yangi nom yoki yo'l", join(path, val(r.name)),
        async (to) => { await api("file.rename", { from: join(path, val(r.name)), to: to.startsWith("/") ? to : join(path, to) }); toast("O'zgartirildi"); redraw(); }) },
      { label: "Nusxa", needs: () => true, run: (r) => ask("Nusxa olish", "Qayerga", join(path, val(r.name)) + ".copy",
        async (to) => { await api("file.copy", { from: join(path, val(r.name)), to: to.startsWith("/") ? to : join(path, to) }); toast("Nusxa olindi"); redraw(); }) },
      { label: "Huquqlar", needs: (r) => val(r.type) !== "link", run: (r) => ask("Huquqlar: " + val(r.name), "Rejim (masalan 644)",
        String(val(r.mode)).replace(/^0/, ""), async (m) => { await api("file.chmod", { path: join(path, val(r.name)), mode: m }); toast("O'zgartirildi"); redraw(); },
        "Fayllar uchun odatda 644, papkalar uchun 755.") },
      { label: "Arxivlash", needs: () => true, run: (r) => ask("ZIP arxiv", "Arxiv nomi", join(path, val(r.name)) + ".zip",
        async (to) => { await api("file.zip", { path: join(path, val(r.name)), to }); toast("Arxivlandi"); redraw(); }) },
      { label: "Arxivdan chiqarish", needs: (r) => ARCHIVE.test(val(r.name)), run: (r) => ask("Arxivni ochish", "Qaysi papkaga", path,
        async (to) => { await api("file.extract", { path: join(path, val(r.name)), to }); toast("Arxiv ochildi"); redraw(); },
        "Mavjud fayllar almashtirilmaydi.") },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "O'chirish", ok: "O'chirish", text: `${join(path, val(r.name))} butunlay o'chiriladi.` })) {
          act("O'chirildi", () => api("file.delete", { path: join(path, val(r.name)) }), redraw);
        } } },
    ] }));
}

page("files", { title: "Fayllar", icon: "folder", group: "services", color: "#16a34a", when: () => session.hostingView(), render });
