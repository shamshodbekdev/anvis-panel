// The audit log (administrators): who did what, from where, and how it ended.
import { h } from "../dom.js";
import { api, session, val, rows } from "../api.js";
import { page } from "../shell.js";
import { list, tag } from "../ui.js";

page("journal", { title: "Jurnal", icon: "activity", group: "manage", color: "#64748b",
  when: () => session.admin() && !session.acting,
  async render(el) {
    const doc = await api("journal", { limit: 500 }, "");
    el.append(list({ title: "So'nggi 500 ta amal", rows: rows(doc), emptyState: "Hali amal yo'q",
      filters: [
        { key: "all", label: "Hammasi", test: () => true },
        { key: "bad", label: "Xatolar", test: (r) => val(r.result) !== "ok" },
      ],
      columns: [
        { label: "Vaqt (UTC)", key: "time", mono: true },
        { label: "Kim", key: "user" },
        { label: "Amal", key: "func", cell: (r) => h("b", { class: "mono" }, val(r.func)) },
        { label: "Nima", key: "target" },
        { label: "Natija", text: (r) => val(r.result), cell: (r) => (val(r.result) === "ok" ? tag("green", "ok")
          : h("span", { class: "tag red clip", title: val(r.result) }, val(r.result))) },
        { label: "IP", key: "ip", mono: true, hideSmall: true },
      ] }));
  } });
