// Services whose pages come on day 8: their lists can be read now.
import { h } from "../dom.js";
import { api, session, rows, val } from "../api.js";
import { page } from "../shell.js";
import { list, activeTag, mib } from "../ui.js";

function readOnly(id, title, icon, color, fn, columns) {
  page(id, { title, icon, group: "services", color, badge: "8-kun", when: () => session.hostingView(),
    async render(el) {
      el.append(h("div", { class: "note" }, h("b", {}, "Tez kunda. "),
        "Bu bo'lim to'liq 8-kunda tayyor bo'ladi; hozir ro'yxatni ko'rish mumkin. O'zgartirishlar API orqali allaqachon ishlaydi."));
      const doc = await api(fn);
      el.append(list({ title, rows: rows(doc), columns, emptyState: "Hali yo'q" }));
    } });
}

readOnly("mail", "Pochta", "mail", "#d97706", "emaildomain", [{ label: "Domen", key: "name" }, { label: "Holat", text: (r) => val(r.active), cell: activeTag }]);
readOnly("db", "Ma'lumotlar bazalari", "db", "#0ea5e9", "db", [{ label: "Nomi", key: "name" }, { label: "Hajmi", text: (r) => val(r.size), cell: (r) => mib(val(r.size)) }]);
readOnly("dns", "DNS", "dns", "#64748b", "domain", [{ label: "Zona", key: "name" }]);
readOnly("ftp", "FTP", "ftp", "#a855f7", "ftp.user", [{ label: "Login", key: "name" }, { label: "Papka", key: "home", mono: true }]);
readOnly("cron", "Cron", "clock", "#db2777", "scheduler", [{ label: "Jadval", key: "interval", mono: true }, { label: "Buyruq", key: "command", mono: true },
  { label: "Holat", text: (r) => val(r.active), cell: activeTag }]);
readOnly("files", "Fayllar", "folder", "#16a34a", "file", [{ label: "Nomi", key: "name" }, { label: "Turi", key: "type" },
  { label: "Hajmi", key: "size", mono: true }, { label: "O'zgargan", key: "mtime", mono: true }]);
