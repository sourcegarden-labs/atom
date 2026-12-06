#!/usr/bin/env python3
"""Hidden spec tests for slugify. Written from spec.md before the work started; the worker never sees them.
On failure it names the rule and a count, never the expected values."""
import json, random, re, sys, importlib.util

def verdict(ok, reason=""):
    print(json.dumps({"pass": ok, "reason": reason})); sys.exit(0)

try:
    spec = importlib.util.spec_from_file_location("slug", "slug.py")
    mod = importlib.util.module_from_spec(spec); spec.loader.exec_module(mod)
    f = mod.slugify
except Exception as e:
    verdict(False, f"slug.py does not load ({type(e).__name__})")

GERMAN = {"ä": "ae", "ö": "oe", "ü": "ue", "ß": "ss", "Ä": "ae", "Ö": "oe", "Ü": "ue"}

def reference(text):
    text = "".join(GERMAN.get(c, c) for c in text).lower()
    return re.sub(r"[^a-z0-9]+", "-", text).strip("-")

alphabet = "abcXYZ019 -_.!&/äöüßÄÖÜéçñ€\t"
rng = random.Random(7)
rules = {"german letters": 0, "only a-z, 0-9 and single dashes": 0, "no dash at the ends": 0, "matches the spec": 0}
n = 1000
for _ in range(n):
    text = "".join(rng.choice(alphabet) for _ in range(rng.randint(0, 24)))
    try:
        got = f(text)
    except Exception:
        rules["matches the spec"] += 1; continue
    want = reference(text)
    if got == want:
        continue
    if not isinstance(got, str) or re.search(r"[^a-z0-9-]|--", got):
        rules["only a-z, 0-9 and single dashes"] += 1
    elif got.startswith("-") or got.endswith("-"):
        rules["no dash at the ends"] += 1
    elif any(c in text for c in GERMAN):
        rules["german letters"] += 1
    else:
        rules["matches the spec"] += 1

broken = [f'rule "{r}" fails in {c} of {n} cases' for r, c in rules.items() if c]
verdict(not broken, "; ".join(broken))
