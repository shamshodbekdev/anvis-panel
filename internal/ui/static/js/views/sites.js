// Sites: create (with a temporary self-signed certificate), settings, Let's Encrypt,
// suspend, delete. Administrators see every account's sites and may create one for
// an account.
import { h, icon } from "../dom.js";
import { api, session, val, rows, slist, on } from "../api.js";
import { page, go } from "../shell.js";
import { list, drawer, confirm, input, select, check, section, activeTag, tag, act, toast } from "../ui.js";

const DOMAIN = "(?=.{1,253}$)([a-zA-Z0-9]([a-zA-Z0-9\\-]{0,61}[a-zA-Z0-9])?\\.)+[a-zA-Z]{2,63}";

async function newSite(redraw, owners) {
  const form = await api("webdomain.edit", {}, session.acting || (owners.length ? owners[0].key : ""));
  const php = slist(form, "php_lsapi_version");
  drawer("Yangi sayt", [
    owners.length ? select("Egasi", "owner", owners, owners[0].key, "Sayt shu foydalanuvchiga tegishli bo'ladi.") : null,
    input("Domen", "name", { required: true, pattern: DOMAIN, placeholder: "mening-saytim.uz", autocapitalize: "none", spellcheck: "false" }),
    input("Qo'shimcha nomlar (alias)", "aliases", { placeholder: "bo'sh qolsa: www.<domen>", spellcheck: "false" },
      "Bir nechta bo'lsa, bo'sh joy bilan ajrating."),
    php.length ? select("PHP versiyasi", "php_lsapi_version", php, php[php.length - 1].key) : null,
    check("HTTPS", "secure", true, "Darhol vaqtinchalik sertifikat bilan; keyin Let's Encrypt'dan bepul sertifikat oling."),
  ], { submit: "Yaratish", onSubmit: async (fd) => {
    const name = String(fd.get("name")).trim().toLowerCase();
    const p = { sok: "ok", name, php: "on", php_mode: "php_mode_lsapi" };
    if (fd.get("aliases")) p.aliases = String(fd.get("aliases")).trim();
    if (fd.get("php_lsapi_version")) p.php_lsapi_version = fd.get("php_lsapi_version");
    if (fd.get("secure")) Object.assign(p, { secure: "on", ssl_cert: "selfsigned" });
    await api("webdomain.edit", p, session.acting || fd.get("owner"));
    toast("Sayt yaratildi: " + name);
    redraw();
  } });
}

async function editSite(owner, name, redraw) {
  const d = await api("webdomain.edit", { elid: name }, owner);
  const php = slist(d, "php_lsapi_version");
  const certs = slist(d, "ssl_cert").filter((o) => !["selfsigned", "letsencrypt", "ssl_not_used"].includes(o.key));
  drawer("Sayt: " + name, [
    h("dl", { class: "facts" }, h("dt", {}, "Papka"), h("dd", { class: "mono" }, val(d.docroot)),
      h("dt", {}, "Egasi"), h("dd", {}, owner)),
    input("Alias'lar", "aliases", { value: val(d.aliases), spellcheck: "false" }, "Bo'sh joy bilan ajrating."),
    php.length ? select("PHP versiyasi", "php_lsapi_version", php, val(d.php_lsapi_version)) : null,
    section("HTTPS",
      check("HTTPS yoqilgan", "secure", on(d.secure)),
      certs.length ? select("Sertifikat", "ssl_cert", certs, val(d.ssl_cert)) : null,
      check("HTTP'dan HTTPS'ga yo'naltirish", "redirect_http", on(d.redirect_http)),
      check("HSTS", "hsts", on(d.hsts), "Brauzerlar saytni faqat HTTPS orqali ochadi.")),
    section("Tezlik", check("Gzip siqish", "srv_gzip", on(d.srv_gzip))),
  ], { submit: "Saqlash", wide: true, onSubmit: async (fd) => {
    const p = { sok: "ok", elid: name, aliases: String(fd.get("aliases") || "").trim(),
      secure: fd.get("secure") ? "on" : "off", redirect_http: fd.get("redirect_http") ? "on" : "off",
      hsts: fd.get("hsts") ? "on" : "off", srv_gzip: fd.get("srv_gzip") ? "on" : "off" };
    if (fd.get("php_lsapi_version")) p.php_lsapi_version = fd.get("php_lsapi_version");
    if (fd.get("secure") && fd.get("ssl_cert")) p.ssl_cert = fd.get("ssl_cert");
    await api("webdomain.edit", p, owner);
    toast("Saqlandi"); redraw();
  } });
}

export async function orderCert(owner, site) {
  const f = await api("letsencrypt.generate", { domain_name: site }, owner);
  const names = val(f.domain).split(/\s+/).filter(Boolean);
  drawer("Let's Encrypt: " + site, [
    h("p", { class: "muted" }, "Bepul sertifikat 90 kun amal qiladi va o'zi yangilanadi. Domen shu serverga yo'naltirilgan bo'lishi kerak."),
    input("Sertifikat nomi", "crtname", { value: val(f.crtname), required: true, pattern: "[A-Za-z0-9._\\-]+" }),
    section("Nomlar", names.map((n) => check(n, "n:" + n, true))),
    input("Email", "email", { value: val(f.email), type: "email" }, "Muammo bo'lsa xabar shu manzilga keladi."),
    check("Tayyor bo'lgach saytga o'rnatish", "enable_cert", true),
  ], { submit: "Buyurtma berish", onSubmit: async (fd) => {
    const chosen = names.filter((n) => fd.get("n:" + n));
    if (!chosen.length) throw new Error("Kamida bitta nom tanlang");
    await api("letsencrypt.generate", { sok: "ok", domain_name: site, crtname: fd.get("crtname"), domain: chosen.join(" "),
      email: fd.get("email"), domain_type: "web", enable_cert: fd.get("enable_cert") ? "on" : "off", keylen: "2048" }, owner);
    toast("Buyurtma qabul qilindi: holatini shu yerda kuzating");
    go("ssl");
  } });
}

function sslCell(r) {
  if (!on(r.secure)) return tag("gray", "HTTP");
  if (val(r.ssl_status_le_issued_error)) return tag("red", "SSL xato");
  return tag("green", "HTTPS");
}

async function render(el, ctx) {
  const all = !session.hostingView();
  const [doc, users] = await Promise.all([api("webdomain"), all ? api("user", {}, "") : Promise.resolve({})]);
  const owners = rows(users).filter((u) => on(u.active)).map((u) => ({ key: val(u.name), label: val(u.name) }));
  const ownerOf = (r) => session.acting || val(r.owner) || session.user;
  const redraw = ctx.redraw;
  el.append(list({
    title: "Saytlar", rows: rows(doc), onOpen: (r) => editSite(ownerOf(r), val(r.name), redraw),
    emptyState: all ? "Serverda hali sayt yo'q" : "Hali sayt yo'q — «Yangi sayt» tugmasini bosing",
    filters: [
      { key: "all", label: "Hammasi", test: () => true },
      { key: "http", label: "HTTPS'siz", test: (r) => !on(r.secure) },
      { key: "off", label: "To'xtatilgan", test: (r) => !on(r.active) },
    ],
    columns: [
      { label: "Domen", key: "name", cell: (r) => h("span", { class: "site" }, h("b", {}, val(r.name)),
        h("a", { href: (on(r.secure) ? "https://" : "http://") + val(r.name) + "/", target: "_blank", rel: "noopener noreferrer",
          title: "Saytni ochish", "aria-label": "Saytni ochish: " + val(r.name), onclick: (e) => e.stopPropagation() }, icon("external", 14))) },
      ...(all ? [{ label: "Egasi", key: "owner" }] : []),
      { label: "Holat", text: (r) => val(r.active), cell: activeTag },
      { label: "SSL", text: (r) => val(r.secure), cell: sslCell },
      { label: "PHP", text: (r) => (on(r.php) ? val(r.php_version) || "ha" : "—"), hideSmall: true },
      { label: "Papka", key: "docroot", mono: true, hideSmall: true },
    ],
    actions: [
      ...(all && !owners.length ? [] : [{ label: "Yangi sayt", icon: "plus", primary: true, run: () => newSite(redraw, all ? owners : []) }]),
      { label: "Sozlash", needs: () => true, run: (r) => editSite(ownerOf(r), val(r.name), redraw) },
      { label: "Let's Encrypt", needs: (r) => on(r.active), run: (r) => orderCert(ownerOf(r), val(r.name)) },
      { label: "To'xtatish", needs: (r) => on(r.active), run: async (r) => {
        if (await confirm({ title: "Saytni to'xtatish", ok: "To'xtatish", text: `${val(r.name)} vaqtincha ishlamay qoladi; fayllari saqlanadi.` })) {
          act("Sayt to'xtatildi", () => api("webdomain.suspend", { elid: val(r.name) }, ownerOf(r)), redraw);
        } } },
      { label: "Yoqish", needs: (r) => !on(r.active), run: (r) => act("Sayt yoqildi", () => api("webdomain.resume", { elid: val(r.name) }, ownerOf(r)), redraw) },
      { label: "O'chirish", danger: true, needs: () => true, run: async (r) => {
        if (await confirm({ title: "Saytni o'chirish", ok: "O'chirish", typed: val(r.name),
          text: `${val(r.name)} sozlamalari va loglari o'chiriladi. Fayllar va sertifikat saqlanib qoladi.` })) {
          act("Sayt o'chirildi", () => api("webdomain.delete", { elid: val(r.name) }, ownerOf(r)), redraw);
        } } },
    ],
  }));
  if (ctx.params.get("new")) { history.replaceState(null, "", "#/sites"); newSite(redraw, all ? owners : []); }
}

page("sites", { title: "Saytlar", icon: "globe", group: "hosting", color: "#0891b2", render });
