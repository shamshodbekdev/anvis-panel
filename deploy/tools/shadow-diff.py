#!/usr/bin/env python3
"""Compare AnvisPanel's /ispmgr answers with the panel it replaces, field by field.

Run as root on the hosting node while both panels hold the same state (right after an
import). For every read function and every account it calls the old panel through mgrctl
and AnvisPanel over HTTP, flattens both answers the way the clients do and reports:

  - fields only one side sends,
  - fields whose values differ, with the values MASKED (digits -> 9, letters -> a), so the
    report can be shared: it never contains customer names, domains or paths.

Usage:
  ANVIS_URL=http://127.0.0.1:1600 ANVIS_AUTH=user:password \
      shadow-diff.py [--funcs user,webdomain,...] [--accounts uxs1,...] [--ignore f.field,...]

Exit status 0 when there are no differences outside --ignore, 1 otherwise.
"""
import argparse
import collections
import json
import os
import re
import subprocess
import sys
import urllib.parse
import urllib.request

MGRCTL = "/usr/local/mgr5/sbin/mgrctl"
ADMIN_FUNCS = ["user", "preset", "webdomain"]
ACCOUNT_FUNCS = ["webdomain", "sslcert", "domain", "emaildomain", "email", "db", "ftp.user", "scheduler", "userstat"]


def flatten(v):
    if isinstance(v, dict):
        out = v.get("$", "")
        return str(out), v.get("$orig", "")
    if v is None:
        return "", ""
    return str(v), ""


def rows(doc):
    el = doc.get("elem") or []
    el = el if isinstance(el, list) else [el]
    out = []
    for e in el:
        r = {}
        for k, v in e.items():
            val, orig = flatten(v)
            r[k] = val
            if orig:
                r[k + "#orig"] = orig
        out.append(r)
    return out


def key_of(func, r):
    # a cron job's key is the panel's own handle (the live one encodes the job, AnvisPanel's
    # is a number): the same job is the same schedule and command
    if func == "scheduler":
        return r.get("interval", "") + "\t" + r.get("command", "")
    for k in ("name#orig", "key", "name", "id"):
        if r.get(k):
            return r[k]
    return json.dumps(r, sort_keys=True)


def mask(v):
    v = re.sub(r"[0-9]+", "9", v)
    v = re.sub(r"[A-Za-z]+", "a", v)
    return v[:40]


def live(func, su):
    args = [MGRCTL, "-m", "ispmgr", func, "-o", "json"] + ([f"su={su}"] if su else [])
    out = subprocess.run(args, capture_output=True, text=True, timeout=120).stdout
    return json.loads(out)["doc"]


def anvis(url, auth, func, su):
    form = {"func": func, "out": "json", "authinfo": auth}
    if su:
        form["su"] = su
    req = urllib.request.Request(url.rstrip("/") + "/ispmgr", data=urllib.parse.urlencode(form).encode())
    with urllib.request.urlopen(req, timeout=60) as resp:
        return json.load(resp)["doc"]


def live_form(func, su, elid):
    args = [MGRCTL, "-m", "ispmgr", func, f"elid={elid}", "-o", "json"] + ([f"su={su}"] if su else [])
    return json.loads(subprocess.run(args, capture_output=True, text=True, timeout=120).stdout)["doc"]


def anvis_form(url, auth, func, su, elid):
    form = {"func": func, "out": "json", "authinfo": auth, "elid": elid}
    if su:
        form["su"] = su
    req = urllib.request.Request(url.rstrip("/") + "/ispmgr", data=urllib.parse.urlencode(form).encode())
    with urllib.request.urlopen(req, timeout=60) as resp:
        return json.load(resp)["doc"]


def slist_keys(doc, name):
    for s in doc.get("slist") or []:
        if s.get("$name") == name:
            vals = s.get("val") or []
            vals = vals if isinstance(vals, list) else [vals]
            return {v.get("$key") for v in vals}
    return set()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--funcs", default="")
    ap.add_argument("--accounts", default="")
    ap.add_argument("--ignore", default="", help="func.field pairs known to differ")
    ap.add_argument("--forms", action="store_true", help="also compare webdomain.edit and preset.edit forms")
    a = ap.parse_args()
    url, auth = os.environ["ANVIS_URL"], os.environ["ANVIS_AUTH"]
    funcs = a.funcs.split(",") if a.funcs else None
    ignore = set(filter(None, a.ignore.split(",")))
    accounts = a.accounts.split(",") if a.accounts else sorted(
        l.split(":")[0] for l in open("/etc/passwd") if l.startswith("uxs"))

    calls = [(f, None) for f in ADMIN_FUNCS] + [(f, acc) for f in ACCOUNT_FUNCS for acc in accounts]
    if funcs:
        calls = [c for c in calls if c[0] in funcs]

    only_live = collections.Counter()
    only_anvis = collections.Counter()
    diffs = collections.defaultdict(collections.Counter)
    rowdiff = collections.Counter()
    errors = collections.Counter()
    compared = collections.Counter()

    for func, su in calls:
        tag = func + ("(su)" if su else "")
        try:
            ld, ad = live(func, su), anvis(url, auth, func, su)
        except Exception as e:  # noqa: BLE001 - report and continue
            errors[f"{tag}: {type(e).__name__}"] += 1
            continue
        if "error" in ld or "error" in ad:
            le = ld.get("error", {}).get("$type") if "error" in ld else None
            ae = ad.get("error", {}).get("$type") if "error" in ad else None
            if le != ae:
                errors[f"{tag}: error live={le} anvis={ae}"] += 1
            continue
        lrows = {key_of(func, r): r for r in rows(ld)}
        arows = {key_of(func, r): r for r in rows(ad)}
        if set(lrows) != set(arows):
            rowdiff[f"{tag}: rows live-only={len(set(lrows) - set(arows))} anvis-only={len(set(arows) - set(lrows))}"] += 1
        for k in set(lrows) & set(arows):
            lr, ar = lrows[k], arows[k]
            compared[tag] += 1
            for f in set(lr) | set(ar):
                if f"{func}.{f.split('#')[0]}" in ignore:
                    continue
                if f not in ar:
                    only_live[f"{tag}.{f}"] += 1
                elif f not in lr:
                    only_anvis[f"{tag}.{f}"] += 1
                elif lr[f] != ar[f]:
                    diffs[f"{tag}.{f}"][f"live={mask(lr[f])!r} anvis={mask(ar[f])!r}"] += 1

    if a.forms:
        form_fields = ["name", "aliases", "active", "php_mode", "php_lsapi_version", "ssl_cert", "secure",
                       "redirect_http", "hsts", "redirect_www", "srv_gzip", "srv_cache", "docroot", "owner",
                       "email", "ipaddrs", "gzip_level", "expire_times", "expire_period", "elid"]
        targets = [("webdomain.edit", acc, r["name"]) for acc in accounts
                   for r in rows(live("webdomain", acc))]
        targets += [("preset.edit", None, r["name"]) for r in rows(live("preset", None))]
        for func, su, elid in targets:
            tag = func + ("(su)" if su else "")
            try:
                ld = live_form(func, su, elid)
                ad = anvis_form(url, auth, func, su, elid)
            except Exception as e:  # noqa: BLE001
                errors[f"{tag}: {type(e).__name__}"] += 1
                continue
            if "error" in ld or "error" in ad:
                errors[f"{tag}: error live={ld.get('error', {}).get('$type')} anvis={ad.get('error', {}).get('$type')}"] += 1
                continue
            compared[tag] += 1
            fields = form_fields if func == "webdomain.edit" else [k for k in ld if k.startswith("limit_")
                                                                 and not k.endswith(("_enabled", "_inaccess"))]
            for f in fields:
                if f"{func}.{f}" in ignore:
                    continue
                lv, av = flatten(ld.get(f))[0], flatten(ad.get(f))[0]
                if f not in ld and f not in ad:
                    continue
                if lv != av:
                    diffs[f"{tag}.{f}"][f"live={mask(lv)!r} anvis={mask(av)!r}"] += 1
            for name in ("php_lsapi_version", "ssl_cert", "redirect_www", "php_mode"):
                lk, ak = slist_keys(ld, name), slist_keys(ad, name)
                if func == "webdomain.edit" and lk != ak:
                    diffs[f"{tag}.slist.{name}"][f"live-only={len(lk - ak)} anvis-only={len(ak - lk)}"] += 1

    def section(title, c):
        print(f"\n== {title} ({sum(c.values())})")
        for k, n in sorted(c.items()):
            print(f"  {n:4}  {k}")

    print("rows compared:", dict(compared))
    section("errors", errors)
    section("row sets differ", rowdiff)
    section("fields only the old panel sends", only_live)
    section("fields only AnvisPanel sends", only_anvis)
    print(f"\n== values differ ({sum(sum(c.values()) for c in diffs.values())})")
    for field in sorted(diffs):
        for d, n in diffs[field].most_common(3):
            print(f"  {n:4}  {field}: {d}")
    bad = errors or rowdiff or only_live or only_anvis or diffs
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main()
