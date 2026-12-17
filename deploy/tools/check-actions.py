#!/usr/bin/env python3
"""Every action a workflow uses must run on a Node.js version GitHub still supports, or
each run carries a deprecation warning. Reads the action.yml of each `uses:` at its ref."""
import glob, re, sys, urllib.request

SUPPORTED = {"node24", "composite", "docker"}
bad = 0
for wf in sorted(glob.glob(".github/workflows/*.yml")):
    for owner_repo, ref in sorted(set(re.findall(r"uses:\s*([\w.-]+/[\w.-]+)@([\w.-]+)", open(wf).read()))):
        using = None
        for name in ("action.yml", "action.yaml"):
            url = f"https://raw.githubusercontent.com/{owner_repo}/{ref}/{name}"
            try:
                req = urllib.request.Request(url, headers={"User-Agent": "anvis-ci-local"})
                text = urllib.request.urlopen(req, timeout=20).read().decode()
            except Exception:
                continue
            m = re.search(r"^\s+using:\s*['\"]?([\w.-]+)", text, re.M)
            using = m.group(1) if m else "?"
            break
        ok = using in SUPPORTED
        bad += not ok
        print(f"{'ok  ' if ok else 'FAIL'} {wf}: {owner_repo}@{ref} runs on {using}")
sys.exit(1 if bad else 0)
