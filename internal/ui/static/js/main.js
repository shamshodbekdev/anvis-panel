// AnvisPanel's pages: start-up.
import { api, session, val, whenExpired } from "./api.js";
import { render } from "./shell.js";
import { toast } from "./ui.js";
import { loadBrand, loadPublicBrand } from "./brand.js";
import "./views/login.js";
import "./views/dashboard.js";
import "./views/users.js";
import "./views/presets.js";
import "./views/sites.js";
import "./views/ssl.js";
import "./views/mail.js";
import "./views/db.js";
import "./views/dns.js";
import "./views/ftp.js";
import "./views/cron.js";
import "./views/apps.js";
import "./views/files.js";
import "./views/resources.js";
import "./views/resellers.js";
import "./views/branding.js";
import "./views/setup.js";
import "./views/journal.js";
import "./views/profile.js";

// light by default; dark when chosen (the button in the top bar)
if (localStorage.getItem("anvis.theme") === "dark") document.documentElement.classList.add("dark");

whenExpired(() => { toast("Sessiya tugadi, qayta kiring", true); render(); });

// A one-time sign-in link (the billing system's "open the panel") arrives as
// #key=…&username=…: the fragment never reaches a server. It is removed from the
// address at once and the key is spent for a session.
async function keySignIn() {
  const p = new URLSearchParams(location.hash.slice(1));
  const user = p.get("username"), key = p.get("key");
  if (!user || !key) return;
  history.replaceState(null, "", location.pathname + location.search);
  try {
    const d = await api("auth", { username: user, key });
    session.start(val(d.auth), val(d.user), val(d.level));
  } catch (e) {
    toast("Kirish havolasi eskirgan yoki allaqachon ishlatilgan", true);
  }
}

window.addEventListener("hashchange", render);
// the look first (by the address), then the account's own once signed in
loadPublicBrand().then(keySignIn).then(() => (session.id ? loadBrand() : null)).then(render);
