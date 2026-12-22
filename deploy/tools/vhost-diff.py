#!/usr/bin/env python3
"""Compares the web server configuration AnvisPanel renders with what a node runs now.

    anvisd web-spec | vhost-diff.py --agent anvis-agent [--backend-ip IP] [--dhparam FILE]

Both sides are parsed into trees and compared by meaning, not text: directive order inside
a block is ignored except where the servers care (regex locations in nginx), names in
server_name/ServerAlias are compared as sets. Differences that are deliberate are listed in
EQUIVALENT and applied to the current files first, so every remaining line is a real
difference. Prints site names and directive shapes only: no secrets.
Exit 0 when nothing differs.
"""
import argparse
import json
import os
import re
import subprocess
import sys

# ---- parsing ---------------------------------------------------------------------------


def nginx_tokens(text):
    i, n = 0, len(text)
    while i < n:
        c = text[i]
        if c.isspace():
            i += 1
        elif c == "#":
            while i < n and text[i] != "\n":
                i += 1
        elif c in "{};":
            yield c
            i += 1
        elif c in "\"'":
            j = i + 1
            while j < n and text[j] != c:
                j += 2 if text[j] == "\\" else 1
            yield text[i + 1:j]
            i = j + 1
        else:
            j = i
            while j < n and not text[j].isspace() and text[j] not in "{};":
                j += 1
            yield text[i:j]
            i = j


def nginx_parse(text):
    """[(name, args tuple, children or None)]"""
    toks = list(nginx_tokens(text))
    pos = 0

    def block():
        nonlocal pos
        out, cur = [], []
        while pos < len(toks):
            t = toks[pos]
            pos += 1
            if t == ";":
                out.append((cur[0], tuple(cur[1:]), None))
                cur = []
            elif t == "{":
                out.append((cur[0], tuple(cur[1:]), block()))
                cur = []
            elif t == "}":
                return out
            else:
                cur.append(t)
        return out

    return block()


def apache_parse(text):
    root = []
    stack = [root]
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("</"):
            stack.pop()
            continue
        if line.startswith("<"):
            head = line[1:-1].split(None, 1)
            node = (head[0].lower(), (head[1] if len(head) > 1 else "",), [])
            stack[-1].append(node)
            stack.append(node[2])
            continue
        parts = line.split(None, 1)
        stack[-1].append((parts[0].lower(), (parts[1] if len(parts) > 1 else "",), None))
    return root


# ---- normal form -----------------------------------------------------------------------

SET_ARGS = {"server_name", "serveralias"}


def normal(tree, ordered_regex=True):
    """A hashable form: a sorted tuple of directives, regex locations kept in order."""
    items, regex = [], []
    for name, args, kids in tree:
        if name in SET_ARGS:
            args = tuple(sorted(" ".join(args).split()))
        if kids is None:
            items.append((name, args))
        elif name == "location" and args and args[0] in ("~", "~*") and ordered_regex:
            regex.append((name, args, normal(kids)))
        else:
            items.append((name, args, normal(kids)))
    return (tuple(sorted(items, key=repr)), tuple(regex))


def flat(norm, prefix=""):
    """Readable lines of a normal form, for reporting."""
    items, regex = norm
    out = []
    for it in list(items) + [(f"{r[0]}[{i}]", r[1], r[2]) for i, r in enumerate(regex)]:
        if len(it) == 2:
            out.append(f"{prefix}{it[0]} {' '.join(it[1])}")
        else:
            out.append(f"{prefix}{it[0]} {' '.join(it[1])} {{")
            out += flat(it[2], prefix + "  ")
            out.append(f"{prefix}}}")
    return out


# ---- deliberate differences ------------------------------------------------------------

# (kind, regex on current text, replacement, why)
EQUIVALENT = [
    ("apache", r"\tInclude (\S+/users-resources/[^/]+)/vhost\.conf\n\tInclude \1/php5_module\.conf\n",
     r"\tIncludeOptional \1/*.conf\n",
     "the two per-account include files become one optional glob (same files)"),
    ("apache", r"\tInclude (\S+/users-resources/[^/]+)/vhost\.conf\n",
     r"\tIncludeOptional \1/*.conf\n", "same, account without the PHP include"),
    ("apache", r"Deny from all", "Require all denied", "Apache 2.4 syntax, same meaning"),
    ("apache-disabled", r"\tIncludeOptional \S+/users-resources/[^/]+/\*\.conf\n", "",
     "suspended sites skip the per-account include (empty files today)"),
    ("nginx-disabled", r"(?m)^[ \t]*index [^;\n]*;\n", "",
     "a disabled site denies every request: its index files do not matter"),
]


def legacy_rate_limit(site, etc="/etc/nginx"):
    """The previous panel's per-site limit (vhosts-resources/<site>/dynamic/reqlimit.conf,
    with a zone of its own in conf.d/isplimitreq.conf) as AnvisPanel writes it: the node's
    zone of the same rate, burst kept, the previous panel's blacklist page gone.
    The agent removes that file when it takes the site over."""
    path = f"{etc}/vhosts-resources/{site}/dynamic/reqlimit.conf"
    if not os.path.exists(path):
        return None
    burst = re.search(r"limit_req zone=\S+ burst=(\d+)", open(path).read())
    rate = None
    try:
        m = re.search(r"zone=" + re.escape(site) + r":\S+ rate=(\d+)r/s", open(f"{etc}/conf.d/isplimitreq.conf").read())
        rate = m and m.group(1)
    except OSError:
        pass
    if not (burst and rate):
        return None
    return [("limit_req", (f"zone=anvis_r{rate}", f"burst={burst.group(1)}"), None),
            ("limit_req_status", ("429",), None)]


def deliberate_nginx(tree, spec):
    """Rules that need structure rather than text."""
    limit = legacy_rate_limit(spec["name"])
    out = []
    for name, args, kids in tree:
        if kids is not None and name == "server":
            kids = list(kids)
            names = {k[0] for k in kids}
            tls = any(k[0] == "listen" and "ssl" in k[1] for k in kids)
            # per-account include: present on every server block (empty directories today)
            if "include" in names and not any(k[0] == "include" and "users-resources" in k[1][0] for k in kids):
                kids.append(("include", (f"/etc/nginx/users-resources/{spec['account']}/*.conf",), None))
            # one Diffie-Hellman parameter file on every TLS block
            if tls and args_dh and "ssl_dhparam" not in names:
                kids.append(("ssl_dhparam", (args_dh,), None))
            # HSTS is sent by disabled sites too
            if tls and spec.get("hsts") and not spec["active"] and "add_header" not in names:
                kids.append(("add_header", ("Strict-Transport-Security",
                                            "max-age=63072000; includeSubDomains; preload"), None))
            if limit:
                kids = [(n, a, k + limit if n == "location" and a == ("@fallback",) else k) for n, a, k in kids]
        out.append((name, args, kids))
    return out


args_dh = None

# ---- main ------------------------------------------------------------------------------


def main():
    global args_dh
    ap = argparse.ArgumentParser()
    ap.add_argument("--agent", default="anvis-agent")
    ap.add_argument("--backend-ip")
    ap.add_argument("--default-ip")
    ap.add_argument("--dhparam")
    ap.add_argument("--cert-dir", default="/var/www/httpd-cert")
    ap.add_argument("-v", action="store_true", help="show every differing line")
    a = ap.parse_args()
    args_dh = a.dhparam

    data = json.load(sys.stdin)
    sites = data["sites"]
    # the agent picks the certificate file that exists (.crtca with chain, else .crt)
    for s in sites:
        if s.get("tls"):
            base = os.path.join(a.cert_dir, s["account"], s["tls"]["cert"])
            s["tls"]["chain"] = os.path.exists(base + ".crtca")
    flags = []
    for f, v in (("--backend-ip", a.backend_ip), ("--default-ip", a.default_ip), ("--dhparam", a.dhparam)):
        if v:
            flags += [f, v]
    r = subprocess.run([a.agent, "render", *flags], input=json.dumps(sites), capture_output=True, text=True)
    if r.returncode != 0:
        sys.exit("render failed: " + r.stderr)
    rendered = {x["name"]: x for x in json.loads(r.stdout)}
    specs = {s["name"]: s for s in sites}

    same = differ = 0
    for name in sorted(rendered):
        x, spec, problems = rendered[name], specs[name], []
        for kind in ("nginx", "apache"):
            new = x[kind]
            path = new["path"] if new else None
            if new is None:
                # sites without an Apache host must not have one now either
                guess = x["nginx"]["path"].replace("/etc/nginx/vhosts", "/etc/httpd/conf/vhosts")
                if os.path.exists(guess):
                    problems.append(f"{kind}: has a file now, AnvisPanel renders none")
                continue
            if not os.path.exists(path):
                # the previous panel removes a disabled site's Apache host; nginx serves the
                # disabled page without it, and AnvisPanel's host denies every request too
                if not (kind == "apache" and not spec["active"]):
                    problems.append(f"{kind}: no current file")
                continue
            cur = open(path).read()
            for k, pat, rep, _ in EQUIVALENT:
                if k == kind or (k == kind + "-disabled" and not spec["active"]):
                    cur = re.sub(pat, rep, cur)
            if kind == "nginx":
                t_cur = deliberate_nginx(nginx_parse(cur), spec)
                t_new = nginx_parse(new["text"])
            else:
                t_cur, t_new = apache_parse(cur), apache_parse(new["text"])
            n_cur, n_new = normal(t_cur), normal(t_new)
            if n_cur != n_new:
                l_cur, l_new = flat(n_cur), flat(n_new)
                only_cur = [l for l in l_cur if l not in l_new]
                only_new = [l for l in l_new if l not in l_cur]
                problems.append(f"{kind}: {len(only_cur)} lines only now, {len(only_new)} only rendered")
                if a.v:
                    problems += ["   - " + l.strip() for l in only_cur[:12]]
                    problems += ["   + " + l.strip() for l in only_new[:12]]
        if problems:
            differ += 1
            print(f"== {name} ({'active' if spec['active'] else 'disabled'}, {spec['backend']['kind']})")
            for p in problems:
                print("  " + p)
        else:
            same += 1
    for name, why in sorted(data.get("skipped", {}).items()):
        print(f"== {name}: not rendered: {why}")
    print(f"\nsites identical in meaning: {same}, different: {differ}, skipped: {len(data.get('skipped', {}))}")
    print("deliberate differences applied:", "; ".join(w for *_, w in EQUIVALENT),
          "; users-resources include and ssl_dhparam on every block; HSTS kept on disabled sites;"
          " a disabled site's Apache host the previous panel removed;"
          " the previous panel's per-site rate limit file becomes a node zone of the same rate")
    sys.exit(0 if differ == 0 and not data.get("skipped") else 1)


if __name__ == "__main__":
    main()
