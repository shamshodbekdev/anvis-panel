#!/usr/bin/env python3
"""Records how every site on the node answers, and says which answer differently later.

    sites-check.py save FILE       (as root, on the node: before the switch)
    sites-check.py compare FILE    (after it, and after every step that touches the sites)

The sites are the server blocks nginx serves (`nginx -T`): each one's first plain server_name,
asked on the address it listens on, over HTTP and HTTPS, the way move-accounts.py asks them
(status, content type, size, PHP or gateway error text). compare asks the saved sites again
and exits 1 when one differs; a dynamic page counts as the same within the same bounds.
"""
import concurrent.futures
import importlib.util
import json
import os
import re
import subprocess
import sys

_spec = importlib.util.spec_from_file_location("move_accounts", os.path.join(os.path.dirname(os.path.abspath(__file__)), "move-accounts.py"))
_ma = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_ma)
probe, same = _ma.probe, _ma.same

IPV4 = re.compile(r"^(\d{1,3}(?:\.\d{1,3}){3})(?::\d+)?$")


def servers(conf):
    """(name, ip) for each server block of an `nginx -T` text, first block wins a name"""
    text = re.sub(r"#[^\n]*", "", conf)
    out, seen = [], set()
    for tok in re.finditer(r"\bserver\s*\{", text):
        depth, i = 1, tok.end()
        while depth and i < len(text):
            depth += {"{": 1, "}": -1}.get(text[i], 0)
            i += 1
        block = text[tok.end():i - 1]
        # the block's own directives, not those of its locations
        flat = re.sub(r"\{[^{}]*\}", "", re.sub(r"\{[^{}]*\}", "", block))
        names = [n for m in re.finditer(r"\bserver_name\s+([^;]+);", flat) for n in m.group(1).split()]
        name = next((n for n in names if n not in ("_", "localhost") and not n.startswith("~") and "*" not in n), None)
        if not name or name in seen:
            continue
        ip = "127.0.0.1"
        for m in re.finditer(r"\blisten\s+([^;\s]+)", flat):
            v = IPV4.match(m.group(1))
            if v and v.group(1) != "0.0.0.0":
                ip = v.group(1)
                break
        seen.add(name)
        out.append((name, ip))
    return out


def ask(pairs):
    with concurrent.futures.ThreadPoolExecutor(8) as pool:
        return dict(zip((n for n, _ in pairs), pool.map(lambda p: probe(*p), pairs)))


def main(argv):
    if len(argv) != 2 or argv[0] not in ("save", "compare"):
        print(__doc__.strip().split("\n\n")[1], file=sys.stderr)
        return 2
    cmd, path = argv
    if cmd == "save":
        r = subprocess.run(["nginx", "-T"], capture_output=True, text=True)
        if r.returncode != 0:
            print(r.stderr.strip(), file=sys.stderr)
            return 1
        pairs = servers(r.stdout)
        seen = ask(pairs)
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            json.dump({"sites": [{"name": n, "ip": ip, "seen": {k: [*v[:3], sorted(v[3])] for k, v in seen[n].items()}}
                                 for n, ip in pairs]}, f, indent=1)
        print(f"saved {len(pairs)} site(s)")
        return 0
    saved = json.load(open(path))["sites"]
    now = ask([(s["name"], s["ip"]) for s in saved])
    bad = 0
    for s in saved:
        why = same({k: (c, t, n, set(e)) for k, (c, t, n, e) in s["seen"].items()}, now[s["name"]])
        if why:
            bad += 1
            print(f"DIFF {s['name']}: {'; '.join(why)}")
    print(f"{len(saved) - bad} of {len(saved)} site(s) answer as before")
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
