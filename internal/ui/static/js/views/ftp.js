// FTP users of the account, each locked into a folder of its home.
import { api, session, val, rows, on } from "../api.js";
import { page } from "../shell.js";
import { list, drawer, confirm, input, activeTag, act, toast } from "../ui.js";
import { passwordField } from "../common.js";

function edit(r, redraw) {
  const create = !r;
  drawer(create ? "Yangi FTP foydalanuvchi" : "FTP: " + val(r.name), [
    create ? input("Login", "name", { required: true, pattern: "[a-zA-Z0-9._\\-]{1,32}", placeholder: "dizayner", spellcheck: "false" },
      "Kirishda shu nom ishlatiladi.") : null,
    passwordField(create ? "Parol" : "Yangi parol", "passwd", create, create ? undefined : "Bo'sh qolsa, o'zgarmaydi."),
    input("Papka", "home", { value: create ? "/www" : val(r.home), required: true, spellcheck: "false" },
      "Foydalanuvchi faqat shu papkani ko'radi (hisobingiz ichida)."),
  ], { submit: create ? "Yaratish" : "Saqlash", onSubmit: async (fd) => {
    const p = { sok: "ok", home: String(fd.get("home")).trim() };
    if (create) p.name = String(fd.get("name")).trim(); else p.elid = val(r.name);
    if (fd.get("passwd")) Object.assign(p, { passwd: fd.get("passwd"), confirm: fd.get("passwd") });
    await api("ftp.user.edit", p);
    toast(create ? "FTP foydalanuvchi yaratildi" : "Saqlandi"); redraw();
  } });
}

async function render(el, ctx) {
  const doc = await api("ftp.user");
  const redraw = ctx.redraw;
  el.append(list({ title: "FTP foydalanuvchilar", rows: rows(doc), onOpen: (r) => edit(r, redraw),
    emptyState: "Hali FTP foydalanuvchi yo'q",
    columns: [
      { label: "Login", key: "name" },
      { label: "Holat", text: (r) => val(r.active), cell: activeTag },
      { label: "Papka", key: "home", mono: true },
    ],
    actions: [
      { label: "Yangi", icon: "plus", primary: true, run: () => edit(null, redraw) },
      { label: "Sozlash", needs: () => true, run: (r) => edit(r, redraw) },
      { label: "To'xtatish", needs: (r) => on(r.active), run: (r) => act("To'xtatildi", () => api("ftp.user.suspend", { elid: val(r.name) }), redraw) },
      { label: "Yoqish", needs: (r) => !on(r.active), run: (r) => act("Yoqildi", () => api("ftp.user.resume", { elid: val(r.name) }), redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "FTP foydalanuvchini o'chirish", ok: "O'chirish", text: `${val(r.name)} endi kira olmaydi. Fayllar saqlanib qoladi.` })) {
          act("O'chirildi", () => api("ftp.user.delete", { elid: val(r.name) }), redraw);
        } } },
    ] }));
}

page("ftp", { title: "FTP", icon: "ftp", group: "services", color: "#a855f7", when: () => session.hostingView(), render });
