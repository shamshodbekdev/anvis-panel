// The panel's look: the name, accent colour and logo of the server or of the reseller
// whose clients sign in. Before sign-in it comes by the address (/brand.json); after,
// from the session (func=branding).
import { api, val } from "./api.js";

export const brand = { name: "AnvisPanel", color: "", logo: "/logo.svg" };
const HEX = /^#[0-9a-f]{6}$/i;


export function applyBrand(b) {
  brand.name = (b && b.name) || "AnvisPanel";
  brand.color = b && HEX.test(b.color || "") ? b.color : "";
  brand.logo = (b && b.logo) || "/logo.svg";
  const root = document.documentElement.style;
  if (brand.color) {
    root.setProperty("--blue", brand.color); // the accent of buttons, links and focus
    root.setProperty("--ring", brand.color + "47");
  } else { ["--blue", "--ring"].forEach((k) => root.removeProperty(k)); }
}

/** before sign-in: the look of the address the panel is opened at */
export async function loadPublicBrand() {
  try {
    const r = await fetch("/brand.json", { credentials: "omit", cache: "no-store" });
    if (r.ok) applyBrand(await r.json());
  } catch (e) { /* the default look */ }
}

/** after sign-in: the look that applies to this account */
export async function loadBrand() {
  try {
    const d = await api("branding", {}, "");
    applyBrand({ name: val(d.name), color: val(d.color), logo: val(d.logo) });
  } catch (e) { /* the default look */ }
}
