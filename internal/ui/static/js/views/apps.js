// Apps of the account: Python and Node.js programs, Telegram bots and workers that run in the
// account's own container, kept running and restarted when they stop; its Redis; SSH access.
import { h, icon } from "../dom.js";
import { api, session, val, rows, on } from "../api.js";
import { page } from "../shell.js";
import { list, drawer, confirm, input, textarea, select, check, section, tag, act, toast, copyText } from "../ui.js";

const VERSIONS = {
  python: ["3.14", "3.12", "3.11", "3.9"],
  node: ["24", "22", "20", "18"],
  other: [""],
};

const RUNTIMES = [
  { key: "python", label: "Python" },
  { key: "node", label: "Node.js" },
  { key: "other", label: "Boshqa (Go, PHP, Ruby, bash …)" },
];

// ready starts: the command most such apps run with
const TEMPLATES = [
  { key: "", label: "Tanlang (ixtiyoriy)" },
  { key: "bot-py", label: "Telegram bot (Python)", runtime: "python", command: "python bot.py" },
  { key: "bot-venv", label: "Telegram bot (Python, venv bilan)", runtime: "python", command: "~/venv/bin/python bot.py" },
  { key: "django", label: "Django (gunicorn)", runtime: "python", socket: true,
    command: "~/venv/bin/gunicorn --bind unix:$ANVIS_SOCKET --workers 2 loyiha.wsgi" },
  { key: "fastapi", label: "FastAPI (uvicorn)", runtime: "python", socket: true, command: "~/venv/bin/uvicorn main:app --uds $ANVIS_SOCKET" },
  { key: "flask", label: "Flask (gunicorn)", runtime: "python", socket: true, command: "~/venv/bin/gunicorn --bind unix:$ANVIS_SOCKET app:app" },
  { key: "bot-node", label: "Telegram bot (Node.js)", runtime: "node", command: "node bot.js" },
  { key: "express", label: "Express / NestJS / Next.js", runtime: "node", socket: true, command: "npm start" },
];

const STATES = {
  running: () => tag("green", "Ishlayapti", true),
  starting: () => tag("amber", "Ishga tushmoqda"),
  stopped: () => tag("red", "To'xtatilgan"),
  unknown: () => tag("gray", "Ko'chirilishini kutmoqda"),
};

function edit(r, redraw, sites) {
  const create = !r;
  const runtime = create ? "python" : val(r.runtime);
  const versionBox = h("div");
  const fillVersions = (rt, chosen) => {
    const vs = VERSIONS[rt] || [""];
    versionBox.replaceChildren(rt === "other" ? "" : select("Versiya", "version",
      vs.map((v) => ({ key: v, label: (rt === "python" ? "Python " : "Node.js ") + v })), chosen || vs[1]));
  };
  fillVersions(runtime, create ? "" : val(r.version));
  const rt = select("Muhit", "runtime", RUNTIMES, runtime);
  rt.querySelector("select").addEventListener("change", (e) => fillVersions(e.target.value, ""));
  const command = input("Ishga tushirish buyrug'i", "command", { required: true, value: create ? "" : val(r.command),
    class: "input mono", spellcheck: "false", placeholder: "python bot.py" },
    "Dastur oldingi planda ishlashi kerak (fonga o'tmasin). To'xtasa, o'zi qayta ishga tushadi.");
  const socket = check("Sayt uchun: $ANVIS_SOCKET'da tinglaydi", "socket", create ? false : on(r.socket),
    "Sayt so'rovlari shu unix socket orqali dasturga keladi.");
  const site = select("Qaysi sayt uchun", "domain",
    [{ key: "", label: "Saytsiz (bot, worker)" }, ...sites.map((n) => ({ key: n, label: n }))], create ? "" : val(r.domain),
    "Shu sayt so'rovlari ilovaga yo'naltiriladi (hosting konteynerga ko'chgandan keyin).");
  const showSite = () => { site.hidden = !socket.querySelector("input").checked; };
  socket.querySelector("input").addEventListener("change", showSite);
  showSite();
  const fields = [];
  if (create) {
    const tpl = select("Tayyor shablon", "template", TEMPLATES, "");
    tpl.querySelector("select").addEventListener("change", (e) => {
      const t = TEMPLATES.find((x) => x.key === e.target.value);
      if (!t || !t.key) return;
      rt.querySelector("select").value = t.runtime;
      fillVersions(t.runtime, "");
      command.querySelector("input").value = t.command;
      socket.querySelector("input").checked = !!t.socket;
      showSite();
    });
    fields.push(tpl,
      input("Nomi", "name", { required: true, pattern: "[a-z0-9][a-z0-9_\\-]{0,39}", maxlength: 40, spellcheck: "false",
        class: "input mono", placeholder: "mybot" }, "Lotin kichik harflari, raqamlar, - va _. Log fayli: ~/logs/apps/<nomi>.log"));
  }
  fields.push(
    h("div", { class: "grid-fields" }, rt, versionBox),
    command,
    input("Papka", "dir", { value: create ? "" : val(r.dir), class: "input mono", spellcheck: "false", placeholder: "www/bot" },
      "Uy papkangiz ichida; bo'sh qolsa — uy papkasi."),
    textarea("Muhit o'zgaruvchilari", "env", { rows: 5, class: "input mono", spellcheck: "false",
      placeholder: "BOT_TOKEN=...\nTZ=Asia/Tashkent" }, "Har qatorda bittadan: KALIT=qiymat. Jurnalga yozilmaydi."),
    socket,
    site,
    check("Yoqilgan", "active", create ? true : on(r.active)),
    section("Qanday tayyorlanadi",
      h("p", { class: "hint" }, "Python: SSH orqali kiring va virtual muhit yarating:"),
      h("pre", { class: "code" }, "python3.12 -m venv ~/venv\n~/venv/bin/pip install -r requirements.txt"),
      h("p", { class: "hint" }, "Node.js: loyiha papkasida npm install (yoki yarn, pnpm)."),
    ),
  );
  const d = drawer(create ? "Yangi ilova" : `Ilova: ${val(r.name)}`, fields, {
    submit: create ? "Yaratish" : "Saqlash", wide: true, onSubmit: async (fd) => {
      const p = { sok: "ok", runtime: fd.get("runtime"), version: fd.get("version") || "", command: String(fd.get("command")).trim(),
        dir: String(fd.get("dir") || "").trim(), env: fd.get("env") || "", socket: fd.get("socket") ? "on" : "off",
        domain: fd.get("socket") ? fd.get("domain") || "" : "",
        active: fd.get("active") ? "on" : "off" };
      if (create) p.name = String(fd.get("name")).trim();
      else p.elid = val(r.key);
      await api("anvis.app.edit", p);
      toast(create ? "Ilova yaratildi" : "Saqlandi"); redraw();
    } });
  // the environment is not in the list: read it from the form
  if (!create) {
    api("anvis.app.edit", { elid: val(r.key) }).then((doc) => {
      const env = d.form.querySelector("[name=env]");
      if (env && !env.value) env.value = val(doc.env);
    }).catch(() => {});
  }
}

async function showLog(r) {
  const pre = h("pre", { class: "log-view" }, "…");
  const refresh = h("button", { class: "btn", type: "button", onclick: () => load() }, icon("refresh"), " Yangilash");
  const load = async () => {
    try {
      const doc = await api("anvis.app.log", { elid: val(r.key) });
      pre.textContent = val(doc.log) || "Log hozircha bo'sh.";
      pre.scrollTop = pre.scrollHeight;
    } catch (e) { pre.textContent = e.message; }
  };
  drawer(`Log: ${val(r.name)}`, [h("div", { class: "row-actions" }, refresh), pre], { wide: true });
  load();
}

async function redisCard(redraw) {
  let doc;
  try { doc = await api("anvis.redis"); } catch { return ""; }
  const enabled = on(doc.enabled);
  const sizes = String(val(doc.sizes)).split(",").filter(Boolean);
  const open = () => drawer("Redis", [
    check("Redis yoqilgan", "enabled", enabled),
    select("Xotira", "memory_mb", sizes.map((m) => ({ key: m, label: m + " MB" })), enabled ? val(doc.memory_mb) : "64"),
    h("p", { class: "hint" }, "Faqat sizniki: boshqa mijozlar unga ulana olmaydi. Ulanish:"),
    h("pre", { class: "code" }, `unix socket: ${val(doc.socket)}`),
  ], { onSubmit: async (fd) => {
    await api("anvis.redis", { sok: "ok", enabled: fd.get("enabled") ? "on" : "off", memory_mb: fd.get("memory_mb") });
    toast("Saqlandi"); redraw();
  } });
  return h("div", { class: "box card-row" },
    h("div", { class: "card-main" }, h("strong", {}, "Redis"), " ",
      enabled ? tag("green", val(doc.memory_mb) + " MB") : tag("gray", "O'chirilgan"),
      h("p", { class: "hint" }, enabled ? val(doc.socket) : "Kesh va navbatlar uchun shaxsiy Redis.")),
    h("button", { class: "btn", type: "button", onclick: open }, "Sozlash"));
}

function sshCard() {
  const user = session.acting || session.user;
  const cmd = `ssh ${user}@${location.hostname}`;
  return h("div", { class: "box card-row" },
    h("div", { class: "card-main" }, h("strong", {}, "SSH va SFTP"), " ",
      h("p", { class: "hint" }, "Hisobingiz paroli bilan kiriladi (tarifingizda SSH bo'lsa). Siz o'z izolyatsiyalangan muhitingizga tushasiz: python, node, php, composer, git hammasi tayyor."),
      h("code", { class: "mono" }, cmd)),
    h("button", { class: "btn", type: "button", onclick: () => copyText(cmd) }, icon("copy"), " Nusxa"));
}

async function render(el, ctx) {
  const redraw = ctx.redraw;
  const [doc, redis, siteDoc] = await Promise.all([api("anvis.app"), redisCard(redraw), api("webdomain").catch(() => ({}))]);
  const sites = rows(siteDoc).map((x) => val(x.name)).filter(Boolean);
  el.append(h("div", { class: "cards-2" }, sshCard(), redis));
  el.append(list({ title: "Ilovalar va botlar", rows: rows(doc), onOpen: (r) => edit(r, redraw, sites),
    emptyState: "Hali ilova yo'q: Telegram bot, Django, FastAPI, Express … qo'shing",
    columns: [
      { label: "Nomi", key: "name", mono: true },
      { label: "Muhit", key: "runtime_name" },
      { label: "Sayt", key: "domain", hideSmall: true },
      { label: "Buyruq", key: "command", mono: true, hideSmall: true },
      { label: "Holat", text: (r) => val(r.state), cell: (r) => (STATES[val(r.state)] || STATES.unknown)() },
      { label: "Qayta ishga tushgan", key: "restarts", hideSmall: true },
    ],
    actions: [
      { label: "Yangi", icon: "plus", primary: true, run: () => edit(null, redraw, sites) },
      { label: "Sozlash", needs: () => true, run: (r) => edit(r, redraw, sites) },
      { label: "Qayta ishga tushirish", needs: (r) => on(r.active), run: (r) => act("Qayta ishga tushirildi", () => api("anvis.app.restart", { elid: val(r.key) }), redraw) },
      { label: "Log", needs: () => true, run: (r) => showLog(r) },
      { label: "To'xtatish", needs: (r) => on(r.active), run: (r) => act("To'xtatildi", () => api("anvis.app.suspend", { elid: val(r.key) }), redraw) },
      { label: "Yoqish", needs: (r) => !on(r.active), run: (r) => act("Yoqildi", () => api("anvis.app.resume", { elid: val(r.key) }), redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Ilovani o'chirish", ok: "O'chirish", text: `${val(r.name)}: dastur to'xtaydi. Fayllaringiz qoladi.` })) {
          act("O'chirildi", () => api("anvis.app.delete", { elid: val(r.key) }), redraw);
        } } },
    ] }));
}

page("apps", { title: "Ilovalar", icon: "cube", group: "services", color: "#2563eb", when: () => session.hostingView(), render });

