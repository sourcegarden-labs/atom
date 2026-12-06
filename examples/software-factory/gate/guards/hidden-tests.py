#!/usr/bin/env python3
"""Hidden spec tests. Written from spec.md before the work started; the worker never sees them.
On failure it names the rule and a count, never the expected values."""
import json, random, sys, importlib.util

def verdict(ok, reason=""):
    print(json.dumps({"pass": ok, "reason": reason})); sys.exit(0)

try:
    spec = importlib.util.spec_from_file_location("split", "split.py")
    mod = importlib.util.module_from_spec(spec); spec.loader.exec_module(mod)
    f = mod.split_cents
except Exception as e:
    verdict(False, f"split.py does not load ({type(e).__name__})")

def reference(total, weights):
    s = sum(weights)
    parts = [total * w // s for w in weights]
    for i in range(total - sum(parts)):
        parts[i] += 1
    return parts

rng = random.Random(42)
rules = {"parts add up to total": 0, "extra cents go first": 0, "floor share": 0}
n = 1000
for _ in range(n):
    weights = [rng.randint(1, 9) for _ in range(rng.randint(1, 6))]
    total = rng.randint(0, 100000)
    try:
        got = list(f(total, weights))
    except Exception:
        rules["parts add up to total"] += 1; continue
    want = reference(total, weights)
    if sum(got) != total: rules["parts add up to total"] += 1
    elif got != want:
        floors = [total * w // sum(weights) for w in weights]
        if any(g < fl for g, fl in zip(got, floors)): rules["floor share"] += 1
        else: rules["extra cents go first"] += 1

broken = [f'rule "{r}" fails in {c} of {n} cases' for r, c in rules.items() if c]
verdict(not broken, "; ".join(broken))
