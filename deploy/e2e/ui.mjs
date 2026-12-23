// The panel's pages in a real browser (Chromium through Playwright) against a real
// node: anvisd and anvis-agent in a disposable Rocky Linux 9 container (ui-it.sh).
// Everything a person would do on day one: sign in, create an account, act for it,
// make a site, look at its certificate, turn two-factor sign-in on and use it,
// suspend and delete the account. Any script error or console error fails the run.
import { chromium } from "playwright";
import { createHmac } from "node:crypto";

const BASE = process.env.PANEL || "http://anvis:1600";
const PW = process.env.STAFF_PW;
let failed = 0;
const problems = [];

function check(name, cond, detail = "") {
  console.log((cond ? "PASS " : "FAIL ") + name + (cond ? "" : "  [" + detail + "]"));
  if (!cond) failed++;
}
let shot = 0;
// with SHOTS set, pictures of the main pages too (to look at the design)
const picture = (name) => (process.env.SHOTS ? page.screenshot({ path: `${process.env.SHOTS}/${name}.png`, fullPage: true, animations: "disabled" }).catch(() => {}) : null);
async function step(name, fn) {
  try { await fn(); console.log("PASS " + name); }
  catch (e) {
    failed++;
    const lines = String(e.message || e).split("\n");
    const what = lines.find((l) => /waiting for/.test(l));
    console.log("FAIL " + name + "  [" + lines[0] + (what ? " " + what.trim() : "") + "]");
    // what the page showed: the address, its messages, and a picture when there is a place for it
    const said = await page.locator(".err, .toast, .note").allTextContents().catch(() => []);
    console.log("     at " + page.url() + (said.filter(Boolean).length ? " | " + said.filter(Boolean).join(" | ") : ""));
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/fail-${++shot}.png`, fullPage: true }).catch(() => {});
    // the next step starts from a page without open panels
    await page.keyboard.press("Escape").catch(() => {});
    await page.keyboard.press("Escape").catch(() => {});
  }
}

// RFC 6238 code from a base32 secret
function totp(secret, at = Date.now()) {
  const abc = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = "";
  for (const c of secret.replace(/\s/g, "")) bits += abc.indexOf(c).toString(2).padStart(5, "0");
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(Math.floor(at / 1000 / 30)));
  const sum = createHmac("sha1", key).update(msg).digest();
  const off = sum[sum.length - 1] & 15;
  return String((sum.readUInt32BE(off) & 0x7fffffff) % 1e6).padStart(6, "0");
}

const browser = await chromium.launch();
const ctx = await browser.newContext({ viewport: { width: 1280, height: 860 } });
const page = await ctx.newPage();
page.on("pageerror", (e) => problems.push("page error: " + e.message));
page.on("console", (m) => { if (m.type() === "error") problems.push("console: " + m.text()); });
// generous: shared CI runners are slower than any machine this is written on; a wait only
// lasts this long when something is wrong
page.setDefaultTimeout(30000);

// a toast shown since the last one a step waited for (an earlier one with the same text may
// still be on screen for a few seconds)
async function toast(text) {
  await page.locator(".toast:not([data-seen])", { hasText: text }).first().waitFor();
  await page.evaluate(() => document.querySelectorAll(".toast").forEach((t) => { t.dataset.seen = "1"; }));
}
const row = (text) => page.locator("tbody tr", { hasText: text }).first();
// toolbar buttons by their whole label ("O'chirish" is not "2FA'ni o'chirish")
const button = (name) => page.locator(".toolbar button").filter({ hasText: new RegExp("^" + name + "$") }).first();
const drawerButton = (name) => page.locator(".drawer footer button", { hasText: name });
async function signIn(user, pw) {
  await page.fill("input[name=username]", user);
  await page.fill("input[name=password]", pw);
  await page.click("button[type=submit]");
}

await step("sign-in page", async () => {
  await page.goto(BASE + "/");
  await page.getByRole("heading", { name: "Hisobingizga kiring" }).waitFor();
  await picture("01-login");
  await page.fill("input[name=password]", "secret");
  await page.locator(".eye").click();
  check("  the eye shows the password", (await page.getAttribute("input[name=password]", "type")) === "text");
  await page.locator(".eye").click();
  check("  and hides it again", (await page.getAttribute("input[name=password]", "type")) === "password");
  await page.fill("input[name=password]", "");
});
await step("a wrong password is refused", async () => {
  await signIn("billing", "not the password");
  await page.locator(".err", { hasText: "Login yoki parol noto'g'ri" }).waitFor();
});
await step("staff sign in: the server dashboard", async () => {
  await signIn("billing", PW);
  await page.locator(".hello", { hasText: "billing" }).waitFor();
  await page.locator(".stat-head", { hasText: /^Foydalanuvchilar$/ }).waitFor();
  await picture("02-dashboard-admin");
});

await step("create an account with a plan", async () => {
  await page.click("a[href='#/users']");
  await button("Yangi").click();
  await page.fill(".drawer input[name=name]", "uitest1");
  await page.fill(".drawer input[name=passwd]", "Ui test password 1");
  await page.selectOption(".drawer select[name=preset]", "nano");
  await picture("03-new-user");
  await drawerButton("Yaratish").click();
  await toast("Foydalanuvchi yaratildi");
  await row("uitest1").waitFor();
  check("  its plan shows", (await row("uitest1").textContent()).includes("nano"));
});
await step("act for the account", async () => {
  await row("uitest1").click();
  await button("Kirish").click();
  await page.locator(".acting", { hasText: "uitest1" }).waitFor();
  await page.locator(".stat-head", { hasText: /^Disk$/ }).waitFor();
  await picture("04-dashboard-account");
});
await step("make a site with HTTPS", async () => {
  await page.click("a[href='#/sites']");
  await page.locator(".toolbar button", { hasText: "Yangi sayt" }).click();
  await page.fill(".drawer input[name=name]", "ui-site.uz");
  await drawerButton("Yaratish").click();
  await toast("Sayt yaratildi");
  await row("ui-site.uz").locator(".tag", { hasText: "HTTPS" }).waitFor();
  await picture("05-sites");
});
await step("the plan's limit holds (nano: one site)", async () => {
  await page.locator(".toolbar button", { hasText: "Yangi sayt" }).click();
  await page.fill(".drawer input[name=name]", "second-site.uz");
  await drawerButton("Yaratish").click();
  await page.locator(".drawer .err").filter({ hasText: /\S/ }).waitFor();
  await page.keyboard.press("Escape");
});
await step("its temporary certificate", async () => {
  await page.click("a[href='#/ssl']");
  await row("ui-site.uz").locator(".tag", { hasText: "Vaqtinchalik" }).waitFor();
});
await step("back to the staff view", async () => {
  await page.locator(".acting button").click();
  await row("uitest1").waitFor();
  check("  no banner", (await page.locator(".acting").count()) === 0);
});

let recovery = [];
await step("turn two-factor sign-in on", async () => {
  await page.click("a[href='#/profile']");
  await page.locator(".box button", { hasText: "Yoqish" }).click();
  await page.locator(".drawer svg.qr path").waitFor();
  await page.locator(".drawer details.more summary").click();
  const secret = (await page.locator(".drawer .secret code").textContent()).replace(/\s/g, "");
  check("  a 32-character secret", secret.length === 32, secret.length);
  await picture("06-totp-setup");
  await page.fill(".drawer input[name=code]", totp(secret));
  await drawerButton("Yoqish").click();
  await page.locator(".drawer h2", { hasText: "Zaxira kodlar" }).waitFor();
  recovery = await page.locator(".drawer .codes li").allTextContents();
  check("  ten recovery codes", recovery.length === 10, recovery.length);
  await drawerButton("Saqladim").click();
  await page.locator(".tag", { hasText: "Yoqilgan" }).waitFor();
});
await step("sign out; the password alone is not enough", async () => {
  await page.click("button[aria-label=Chiqish]");
  await signIn("billing", PW);
  await page.getByRole("heading", { name: "Ikki bosqichli tasdiqlash" }).waitFor();
  await picture("07-login-code");
});
await step("a wrong code is refused", async () => {
  await page.locator(".link", { hasText: "Zaxira koddan" }).click();
  await page.fill("input[name=totp]", "AAAA-AAAA");
  await page.click("button[type=submit]");
  await page.locator(".err", { hasText: "noto'g'ri" }).waitFor();
});
await step("a recovery code signs in", async () => {
  await page.fill("input[name=totp]", recovery[0]);
  await page.click("button[type=submit]");
  await page.locator(".hello", { hasText: "billing" }).waitFor();
});
await step("turn it off with another recovery code", async () => {
  await page.click("a[href='#/profile']");
  await page.locator(".box button", { hasText: "O'chirish" }).click();
  await page.fill(".drawer input[name=code]", recovery[1]);
  await drawerButton("O'chirish").click();
  await page.locator(".tag", { hasText: "O'chirilgan" }).waitFor();
});

// ---- day 8: the services of an account, resellers, resources and branding
const nav = (id) => page.click(`.side a[href='#/${id}']`);
const fill = (name, v) => page.fill(`.drawer [name=${name}]`, v);
await step("an account with every service", async () => {
  await nav("users");
  await button("Yangi").click();
  await fill("name", "svc1");
  await fill("passwd", "Svc test password 1");
  await page.selectOption(".drawer select[name=preset]", "full");
  await drawerButton("Yaratish").click();
  await toast("Foydalanuvchi yaratildi");
  await row("svc1").click();
  await button("Kirish").click();
  await page.locator(".acting", { hasText: "svc1" }).waitFor();
  await nav("sites");
  await page.locator(".toolbar button", { hasText: "Yangi sayt" }).click();
  await fill("name", "svc-site.uz");
  await drawerButton("Yaratish").click();
  await toast("Sayt yaratildi");
});
await step("mail: a domain and a mailbox", async () => {
  await nav("mail");
  await page.locator(".tabs a", { hasText: "Domenlar" }).click();
  await button("Yangi domen").click();
  await page.selectOption(".drawer select[name=name]", "svc-site.uz");
  await drawerButton("Yaratish").click();
  await toast("Pochta domeni yaratildi");
  await row("svc-site.uz").waitFor();
  await page.locator(".tabs a", { hasText: "Pochta qutilari" }).click();
  await button("Yangi quti").click();
  await fill("name", "info");
  await fill("passwd", "Mailbox pass 12");
  await fill("aliases", "sales");
  await picture("11-new-mailbox");
  await drawerButton("Yaratish").click();
  await toast("Pochta qutisi yaratildi");
  await row("info@svc-site.uz").waitFor();
  await picture("12-mail");
});
await step("mail: the domain's DKIM record to copy", async () => {
  await page.locator(".tabs a", { hasText: "Domenlar" }).click();
  await row("svc-site.uz").dblclick();
  await page.locator(".drawer .secret code", { hasText: "v=DKIM1" }).waitFor();
  await page.keyboard.press("Escape");
});
await step("databases: a database with a new user", async () => {
  await nav("db");
  await button("Yangi baza").click();
  await fill("name", "shop");
  await fill("username", "shop");
  await fill("password", "Db user pass 123");
  await drawerButton("Yaratish").click();
  await toast("Baza yaratildi");
  await row("svc1_shop").waitFor();
  await row("svc1_shop").click();
  await button("Foydalanuvchilar").click();
  await page.locator(".drawer li", { hasText: "svc1_shop" }).waitFor();
  await picture("13-db-users");
  await page.keyboard.press("Escape");
});
await step("FTP: a user locked into a folder", async () => {
  await nav("ftp");
  await button("Yangi").click();
  await fill("name", "svcftp");
  await fill("passwd", "Ftp user pass 12");
  await fill("home", "/www/svc-site.uz");
  await drawerButton("Yaratish").click();
  await toast("FTP foydalanuvchi yaratildi");
  await row("svcftp").waitFor();
  await row("svcftp").click();
  await button("To'xtatish").click();
  await row("svcftp").locator(".tag", { hasText: "To'xtatilgan" }).waitFor();
});
await step("cron: a job from a ready schedule, then a custom one", async () => {
  await nav("cron");
  // focus is given as the panel opens, not a frame later (where it would take over whatever
  // field is being typed in by then): read it when the panel enters the page, before any frame
  await page.evaluate(() => {
    window.focusAtOpen = null;
    const seen = new MutationObserver(() => {
      if (document.querySelector(".drawer")) { window.focusAtOpen = document.activeElement?.name || "-"; seen.disconnect(); }
    });
    seen.observe(document.body, { childList: true });
  });
  await button("Yangi").click();
  await page.locator(".drawer [name=command]").waitFor();
  const focused = await page.evaluate(() => window.focusAtOpen);
  check("  the first field has the focus at once", focused === "command", focused);
  await fill("command", "/bin/true");
  await page.selectOption(".drawer select[name=preset]", "0 3 * * *");
  await drawerButton("Yaratish").click();
  await toast("Vazifa yaratildi");
  await row("Har kuni 03:00 da").waitFor();
  await button("Yangi").click();
  await fill("command", "/bin/echo hi");
  await page.selectOption(".drawer select[name=preset]", "custom");
  await fill("input_min", "7");
  await fill("input_hour", "*/2");
  await drawerButton("Yaratish").click();
  await toast("Vazifa yaratildi");
  await row("7 */2 * * *").waitFor();
  await picture("14-cron");
});
await step("apps: a Telegram bot from a template, the account's Redis", async () => {
  await nav("apps");
  await page.locator(".card-row", { hasText: "SSH va SFTP" }).waitFor();
  await button("Yangi").click();
  await page.selectOption(".drawer select[name=template]", "bot-py");
  check("  the template fills the command", await page.inputValue(".drawer [name=command]") === "python bot.py");
  await fill("name", "mybot");
  await fill("dir", "www/bot");
  await fill("env", "BOT_TOKEN=12345:abc");
  await drawerButton("Yaratish").click();
  await toast("Ilova yaratildi");
  // the node has no containers here: the app waits for the account's move
  await row("mybot").locator(".tag", { hasText: "Ko'chirilishini kutmoqda" }).waitFor();
  await page.locator(".card-row", { hasText: "Redis" }).getByRole("button", { name: "Sozlash" }).click();
  await page.locator(".drawer [name=enabled]").check();
  await page.selectOption(".drawer select[name=memory_mb]", "128");
  await drawerButton("Saqlash").click();
  await page.locator(".card-row", { hasText: "128 MB" }).waitFor();
  await picture("15-apps");
});
await step("files: new file and folder, uploads, the editor, preview, choosing several", async () => {
  const tool = (name) => page.locator(".fm-tools button").filter({ hasText: new RegExp("^" + name + "$") }).first();
  const answer = async (value) => { await page.fill(".dialog input[name=v]", value); await page.locator(".dialog button[type=submit]").click(); };
  const item = (name) => page.locator(".menu-item", { hasText: new RegExp("^" + name + "$") }).first();
  await nav("files");
  await row("www").dblclick();
  await page.locator(".crumbs-path a", { hasText: "www" }).waitFor();
  // a folder, from the "Yangi" menu
  await tool("Yangi").click();
  await item("Yangi papka").click();
  await answer("assets");
  await toast("Papka yaratildi");
  await row("assets").waitFor();
  // a new file opens in the editor; Ctrl+S saves it
  await tool("Yangi fayl").click();
  await answer("index.php");
  await toast("Fayl yaratildi");
  const editor = page.locator(".editor-pane textarea[name=content]");
  await editor.waitFor();
  check("  a new file is empty", (await editor.inputValue()) === "", await editor.inputValue());
  await editor.fill("<?php echo 'salom';\n");
  await page.locator(".editor-pane .ed-dirty").waitFor();
  await page.keyboard.press("Control+s");
  await toast("Saqlandi");
  await page.locator(".editor-pane .ed-dirty").waitFor({ state: "hidden" });
  await picture("15-files-editor");
  await page.keyboard.press("Escape");
  await page.locator(".editor-pane").waitFor({ state: "detached" });
  // the same name again: refused, the file is kept
  await tool("Yangi fayl").click();
  await answer("index.php");
  await page.locator(".dialog .err", { hasText: "Allaqachon mavjud" }).waitFor();
  await page.keyboard.press("Escape");
  await page.locator(".dialog").waitFor({ state: "detached" });
  // two files at once, with their progress
  const svgPic = '<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"><rect width="40" height="20" fill="#4f46e5"/></svg>';
  await page.setInputFiles(".fm input[type=file]", [
    { name: "hello.txt", mimeType: "text/plain", buffer: Buffer.from("salom\n") },
    { name: "logo.svg", mimeType: "image/svg+xml", buffer: Buffer.from(svgPic) }]);
  await toast("2 ta fayl yuklandi");
  await row("hello.txt").waitFor();
  await row("logo.svg").waitFor();
  await row("hello.txt").dblclick();
  await editor.waitFor();
  check("  the uploaded text", (await editor.inputValue()) === "salom\n", await editor.inputValue());
  await editor.fill("salom dunyo\n");
  await page.locator(".editor-pane button", { hasText: "Saqlash" }).click();
  await toast("Saqlandi");
  await page.locator(".editor-pane button[aria-label=Yopish]").click();
  await page.locator(".editor-pane").waitFor({ state: "detached" });
  // a picture opens in a preview
  await row("logo.svg").dblclick();
  await page.locator(".preview img").waitFor();
  await page.waitForFunction(() => document.querySelector(".preview img").naturalWidth === 40);
  await page.keyboard.press("Escape");
  await page.locator(".preview").waitFor({ state: "detached" });
  await picture("15-files");
  // permissions from the right-click menu, with the boxes in step
  await row("index.php").click({ button: "right" });
  await item("Huquqlar").click();
  await page.fill(".dialog input[name=mode]", "600");
  const boxes = await page.locator(".perm-grid input").evaluateAll((l) => l.map((c) => c.checked));
  check("  the boxes follow the number", boxes.join() === [true, true, false, false, false, false, false, false, false].join(), boxes.join());
  await page.locator(".dialog button[type=submit]").click();
  await toast("Huquqlar o'zgartirildi");
  await page.locator("tbody tr", { hasText: "index.php" }).filter({ hasText: "rw-------" }).waitFor();
  // several at once: Ctrl+click, a copy into a folder, then a ZIP of them
  await row("hello.txt").click();
  await row("logo.svg").click({ modifiers: ["Control"] });
  await page.locator(".sel-count", { hasText: "2 ta tanlandi" }).waitFor();
  await tool("Nusxa olish").click();
  await answer("/www/assets");
  await toast("Nusxa olindi");
  await row("hello.txt").click();
  await row("logo.svg").click({ modifiers: ["Shift"] }); // index.php, in between, too
  await page.locator(".sel-count", { hasText: "3 ta tanlandi" }).waitFor();
  await page.locator(".fm-tools button", { hasText: "Yana" }).click();
  await item("ZIP arxivlash").click();
  await answer("site.zip");
  await toast("Arxivlandi");
  await row("site.zip").waitFor();
  await page.locator(".seg-btn[data-view=grid]").click();
  await page.locator(".fm-tile", { hasText: "site.zip" }).waitFor();
  await picture("15-files-grid");
  await page.locator(".seg-btn[data-view=list]").click();
  // the copies are in the folder
  await row("assets").dblclick();
  await row("logo.svg").waitFor();
  await row("hello.txt").waitFor();
  await page.locator(".crumbs-path a", { hasText: "www" }).click();
  // deleting several with the Delete key
  await row("hello.txt").click();
  await row("site.zip").click({ modifiers: ["Control"] });
  await row("logo.svg").click({ modifiers: ["Control"] });
  await page.keyboard.press("Delete");
  await page.locator(".dialog", { hasText: "3 ta element" }).waitFor();
  await page.locator(".dialog button[type=submit]").click();
  await toast("O'chirildi");
  for (const n of ["hello.txt", "site.zip", "logo.svg"]) await page.locator("tbody tr", { hasText: n }).waitFor({ state: "detached" });
  await row("index.php").waitFor();
});
await step("DNS: a zone and a record", async () => {
  await nav("dns");
  await button("Yangi zona").click();
  await fill("name", "svc-site.uz");
  await fill("ip", "203.0.113.10");
  await drawerButton("Yaratish").click();
  await toast("Zona yaratildi");
  await row("svc-site.uz").dblclick();
  await page.locator(".files-head h2", { hasText: "svc-site.uz" }).waitFor();
  await row("ns1.e2e-host.uz").waitFor();
  await button("Yangi yozuv").click();
  await fill("name", "api");
  await fill("value", "203.0.113.20");
  await drawerButton("Qo'shish").click();
  await toast("Yozuv qo'shildi");
  await row("203.0.113.20").waitFor();
  await picture("16-dns-records");
});
await step("resources: the account's own use (observe mode)", async () => {
  await nav("resources");
  await page.locator(".note", { hasText: "Kuzatuv rejimi" }).waitFor();
  await page.locator(".chart h2", { hasText: "Protsessor" }).waitFor();
});
await step("staff: every account's resources", async () => {
  await page.locator(".acting button").click();
  await nav("resources");
  await row("svc1").waitFor();
  await picture("17-resources");
  await row("svc1").click();
  await button("Cheklov rejimida").click();
  await page.locator(".drawer li", { hasText: "CPUQuota=100%" }).waitFor();
  await page.keyboard.press("Escape");
});
await step("resellers: create one on a reseller plan", async () => {
  await nav("resellers");
  await button("Yangi reseller").click();
  await fill("name", "agent1");
  await fill("passwd", "Reseller pass 12");
  await drawerButton("Yaratish").click();
  await toast("Reseller yaratildi");
  await row("agent1").waitFor();
  await picture("18-resellers");
});
await step("branding: the server's name and colour", async () => {
  await nav("branding");
  await page.fill("form.form-box input[name=name]", "Xost Panel");
  await page.locator("form.form-box input[type=color]").fill("#0f766e");
  await page.locator("form.form-box button[type=submit]").click();
  await toast("Saqlandi");
  await page.locator(".side .brand", { hasText: "Xost Panel" }).waitFor();
  const accent = await page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue("--blue").trim());
  check("  the accent colour", accent === "#0f766e", accent);
  await picture("19-branding");
});
await step("setup: the checklist on the dashboard, then the name servers", async () => {
  await nav("");
  await page.locator(".setup-note", { hasText: "Serverni sozlash tugallanmagan" }).waitFor();
  await page.locator(".setup-note a").click();
  await page.locator(".setup-step", { hasText: "Panel nomi" }).locator(".tag", { hasText: "Bajarildi" }).waitFor();
  await page.fill(".setup-step input[name=ns]", "ns1.panel-test.uz ns2.panel-test.uz");
  await page.locator(".setup-step", { hasText: "Nom serverlari" }).locator("button[type=submit]").click();
  await toast("Saqlandi");
  await picture("20-setup");
  await page.locator("button", { hasText: "Sozlashni yakunlash" }).click();
  await page.locator(".hello", { hasText: "billing" }).waitFor();
  check("  no checklist once finished", (await page.locator(".setup-note").count()) === 0);
});
await step("plans: create one, change a limit, delete it", async () => {
  await nav("presets");
  await button("Yangi tarif").click();
  await fill("name", "e2e-plan");
  await fill("limit_quota", "3072");
  await fill("limit_cl_cpu", "150");
  await drawerButton("Yaratish").click();
  await toast("Tarif yaratildi");
  await row("e2e-plan").dblclick();
  // the toast comes before the new plan's drawer closes: wait for the drawer that shows the plan
  const saved = await page.waitForFunction(() => [...document.querySelectorAll(".drawer [name=limit_quota]")]
    .some((i) => i.value === "3072"), null, { timeout: 15000 }).then(() => true, () => false);
  check("  saved limit", saved);
  await fill("limit_quota", "4096");
  await picture("21-plan-edit");
  await drawerButton("Saqlash").click();
  await toast("Saqlandi");
  await row("e2e-plan").click();
  await button("O'chirish").click();
  await page.locator(".dialog button[type=submit]").click();
  await toast("Tarif o'chirildi");
  await page.locator("tbody tr", { hasText: "e2e-plan" }).waitFor({ state: "detached" });
});
await step("a plan in use cannot be deleted", async () => {
  await row("full").click();
  await button("O'chirish").click();
  await page.locator(".dialog button[type=submit]").click();
  await page.locator(".toast.bad").first().waitFor();
});
await step("a reseller signs in and sees its own pages", async () => {
  await page.click("button[aria-label=Chiqish]");
  await page.locator(".auth-brand", { hasText: "Xost Panel" }).waitFor();
  await signIn("agent1", "Reseller pass 12");
  await page.locator(".hello", { hasText: "agent1" }).waitFor();
  check("  no resellers page", (await page.locator(".side a[href='#/resellers']").count()) === 0);
  await nav("branding");
  await page.fill("form.form-box input[name=name]", "Agent Host");
  await page.locator("form.form-box button[type=submit]").click();
  await toast("Saqlandi");
  await page.click("button[aria-label=Chiqish]");
  await signIn("billing", PW);
  await page.locator(".hello", { hasText: "billing" }).waitFor();
});
await step("the service account goes with all it has", async () => {
  await nav("users");
  await row("svc1").click();
  await button("O'chirish").click();
  await page.fill(".dialog input", "svc1");
  await page.locator(".dialog button[type=submit]").click();
  await toast("O'chirildi");
  await page.locator("tbody tr", { hasText: "svc1" }).waitFor({ state: "detached" });
});

await step("suspend the account (confirmation)", async () => {
  await page.click("a[href='#/users']");
  await row("uitest1").click();
  await button("To'xtatish").click();
  await page.locator(".dialog button[type=submit]").click();
  await row("uitest1").locator(".tag", { hasText: "To'xtatilgan" }).waitFor();
});
await step("delete it: the button waits for the name", async () => {
  await row("uitest1").click();
  await button("O'chirish").click();
  const ok = page.locator(".dialog button[type=submit]");
  check("  disabled before typing", await ok.isDisabled());
  await page.fill(".dialog input", "uitest1");
  await picture("08-delete-confirm");
  await ok.click();
  await toast("O'chirildi");
  await page.locator("tbody tr", { hasText: "uitest1" }).waitFor({ state: "detached" });
});
await step("the journal shows what was done", async () => {
  await page.click("a[href='#/journal']");
  await row("user.delete").waitFor();
  await row("totp.enable").waitFor();
});
// words that would show a page was left in Uzbek
const UZ = /\b(Yangi|Saqlash|O'chirish|Hammasi|Holat|Qidirish|Foydalanuvchi|Saytlar|Sozlash|yo'q|Parol|Kirish|bilan)\b/;
await step("Russian and English: every page, no Uzbek left", async () => {
  for (const [lng, sites] of [["ru", "Сайты"], ["en", "Sites"]]) {
    await page.selectOption(".top .lang-pick", lng);
    await page.locator(".side a[href='#/sites']", { hasText: sites }).waitFor();
    for (const id of ["", "users", "presets", "resellers", "resources", "branding", "setup", "sites", "journal", "profile"]) {
      await nav(id);
      await page.waitForLoadState("networkidle");
      await page.locator(".content .page").waitFor();
      const text = await page.locator(".shell").innerText();
      const left = text.match(UZ) || text.match(/\b(null|undefined|NaN)\b/);
      check(`  ${lng} #/${id}`, !left, left && left[0]);
    }
    await picture(`22-users-${lng}`);
  }
  await page.selectOption(".top .lang-pick", "uz");
  await page.locator(".side a[href='#/sites']", { hasText: "Saytlar" }).waitFor();
});
await step("the sign-in page in Russian", async () => {
  await page.selectOption(".top .lang-pick", "ru");
  await page.click("button[aria-label='Выйти']");
  await page.getByRole("heading", { name: "Войдите в аккаунт" }).waitFor();
  await picture("23-login-ru");
  const left = (await page.locator(".auth").innerText()).match(UZ);
  check("  no Uzbek left on it", !left, left && left[0]);
  await page.selectOption(".auth-tools .lang-pick", "uz");
  await page.getByRole("heading", { name: "Hisobingizga kiring" }).waitFor();
  await signIn("billing", PW);
  await page.locator(".hello", { hasText: "billing" }).waitFor();
});
await step("the command palette: a page by name, from the keyboard", async () => {
  await page.keyboard.press("Control+k");
  await page.locator(".palette input").waitFor();
  await page.keyboard.type("jurn");
  check("  only what matches", (await page.locator(".pal-item").count()) >= 1, await page.locator(".pal-item").count());
  await picture("24-palette");
  await page.keyboard.press("Enter");
  await page.locator(".crumbs h1", { hasText: "Jurnal" }).waitFor();
  check("  closed after", (await page.locator(".palette").count()) === 0);
  check("  the page says what it is for", (await page.locator(".page-head p").innerText()).length > 20);
  await page.locator(".side-search").click();
  await page.locator(".palette input").waitFor();
  check("  pages opened lately come first", (await page.locator(".pal-group").first().innerText()).toLowerCase() === "so'nggi");
  await page.keyboard.press("Escape");
  await page.locator(".palette").waitFor({ state: "detached" });
});
await step("the narrow menu: icons only, kept after a reload", async () => {
  await page.locator(".rail-btn").click();
  await page.waitForFunction(() => document.querySelector(".side").getBoundingClientRect().width < 100);
  check("  the names are hidden", !(await page.locator(".side a[href='#/journal'] span:not(.nav-ico)").isVisible()));
  await page.reload();
  await page.waitForFunction(() => document.querySelector(".side").getBoundingClientRect().width < 100);
  await picture("25-rail");
  await page.locator(".side nav a[href='#/']").click();
  await page.locator(".hello").waitFor();
  await page.locator(".rail-btn").click();
  await page.waitForFunction(() => document.querySelector(".side").getBoundingClientRect().width > 200);
});
await step("dark theme", async () => {
  await page.click("button[aria-label='Qorong\\'i mavzu']");
  check("  html.dark", await page.evaluate(() => document.documentElement.classList.contains("dark")));
  await picture("09-journal-dark");
});
await step("a phone: the menu slides in", async () => {
  await page.setViewportSize({ width: 390, height: 800 });
  const side = page.locator(".side");
  await page.click(".menu-btn");
  await page.waitForFunction(() => getComputedStyle(document.querySelector(".side")).transform === "none");
  await picture("10-phone-menu");
  await side.locator("a[href='#/sites']").click();
  await page.locator(".crumbs h1", { hasText: "Saytlar" }).waitFor();
  const tabs = page.locator(".tabbar");
  check("  the tab bar is at the thumb", await tabs.isVisible());
  await tabs.locator("a[href='#/users']").click();
  await page.locator(".crumbs h1", { hasText: "Foydalanuvchilar" }).waitFor();
  check("  and marks where you are", await tabs.locator("a.on[href='#/users']").isVisible());
  await picture("26-phone-tabs");
});

check("no script or console errors", problems.length === 0, problems.join(" | "));
await browser.close();
console.log(`\n${failed ? "FAILED" : "OK"}: ${failed} failure(s)`);
process.exit(failed ? 1 : 0);
