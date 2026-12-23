#!/usr/bin/env python3
"""Moves accounts into their containers one by one, and back if a site changed.

    move-accounts.py [--leave] [--dry-run] ACCOUNT...      (as root, on the node, after the switch)

For each account: every site it has is asked over HTTP and HTTPS on the node's own address
(status, content type, size, PHP error text), the account is moved (anvis.container.move),
the sites are asked again, and when one answers differently the account goes back at once
(anvis.container.leave) and is reported. --leave moves the named accounts back. The panel is
reached on 127.0.0.1:1600 with the staff account in ANVIS_AUTH (user:password).

Dynamic pages change between two requests, so a page counts as the same when the status and
type match, a 200 is no smaller than half nor larger than twice what it was, and no PHP or
gateway error text appears that was not there before.
"""
import json
import os
import ssl
import subprocess
import sys
import time
import urllib.parse
import urllib.request

PANEL = os.environ.get("ANVIS_PANEL", "http://127.0.0.1:1600")
ERRORS = ("Fatal error", "Parse error", "Warning: ", "502 Bad Gateway", "503 Service", "504 Gateway",
          "No input file specified", "File not found.", "Primary script unknown")


def call(func, **params):
    params.update(func=func, out="json", authinfo=os.environ["ANVIS_AUTH"])
    req = urllib.request.Request(PANEL + "/ispmgr", data=urllib.parse.urlencode(params).encode())
    with urllib.request.urlopen(req, timeout=600) as r:
        return json.loads(r.read().decode()).get("doc", {})


def val(v):
    return v.get("$", "") if isinstance(v, dict) else (v or "")


def sites(account):
    doc = call("webdomain", su=account)
    rows = doc.get("elem", [])
    rows = rows if isinstance(rows, list) else [rows]
    out = []
    for r in rows:
        name = val(r.get("name"))
        ip = (val(r.get("ipaddr")) or "").split(",")[0].strip()
        if name and val(r.get("active", "on")) != "off":
            out.append((name, ip or "127.0.0.1"))
    return out


def probe(name, ip):
    """status, type, size, error markers for http:// and https:// on the node itself"""
    seen = {}
    for scheme, port in (("http", 80), ("https", 443)):
        r = subprocess.run(["curl", "-sk", "--max-time", "20", "-o", "-", "-w", "\n%{http_code} %{content_type}",
                            "--resolve", f"{name}:{port}:{ip}", f"{scheme}://{name}/"],
                           capture_output=True)
        body, _, tail = r.stdout.rpartition(b"\n")
        code, _, ctype = tail.decode(errors="replace").partition(" ")
        text = body[:200000].decode(errors="replace")
        seen[scheme] = (code, ctype.split(";")[0], len(body), {e for e in ERRORS if e in text})
    return seen


def same(a, b):
    why = []
    for scheme in a:
        (c1, t1, n1, e1), (c2, t2, n2, e2) = a[scheme], b[scheme]
        if c1 != c2:
            why.append(f"{scheme} {c1}->{c2}")
        elif t1 != t2:
            why.append(f"{scheme} type {t1}->{t2}")
        elif c1 == "200" and n1 and not (n1 / 2 <= n2 <= n1 * 2):
            why.append(f"{scheme} size {n1}->{n2}")
        if e2 - e1:
            why.append(f"{scheme} shows {', '.join(sorted(e2 - e1))}")
    return why


def snapshot(account):
    return {name: probe(name, ip) for name, ip in sites(account)}


def move(account, dry):
    before = snapshot(account)
    if dry:
        print(f"{account}: {len(before)} site(s) answer; would move")
        return True
    doc = call("anvis.container.move", elid=account)
    if "error" in doc:
        print(f"{account}: NOT moved: {val(doc['error'].get('msg', doc['error']))}")
        return False
    time.sleep(3)  # the container's PHP-FPM starts
    changed = {}
    for _ in range(3):
        after = snapshot(account)
        changed = {n: w for n in before if (w := same(before[n], after.get(n, before[n])))}
        if not changed:
            break
        time.sleep(5)
    if changed:
        back = call("anvis.container.leave", elid=account)
        state = "back on the node's PHP" if "error" not in back else f"LEAVE FAILED: {back['error']}"
        print(f"{account}: sites changed, {state}")
        for n, w in changed.items():
            print(f"    {n}: {'; '.join(w)}")
        return False
    print(f"{account}: moved, {len(before)} site(s) answer as before")
    return True


def main(argv):
    leave = "--leave" in argv
    dry = "--dry-run" in argv
    accounts = [a for a in argv if not a.startswith("--")]
    if not accounts or "ANVIS_AUTH" not in os.environ:
        sys.exit(__doc__)
    bad = 0
    for a in accounts:
        if leave:
            d = call("anvis.container.leave", elid=a)
            print(f"{a}: {'back on the node' if 'error' not in d else d['error']}")
            bad += "error" in d
        else:
            bad += not move(a, dry)
    return 1 if bad else 0


if __name__ == "__main__":
    ssl._create_default_https_context = ssl._create_unverified_context
    sys.exit(main(sys.argv[1:]))
