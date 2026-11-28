"""verify.py <cast>: fail if any screen state after any event shows plan-usage meter values."""
import json, re, sys
import pyte
lines = open(sys.argv[1]).read().splitlines(); h = json.loads(lines[0])
sc = pyte.Screen(h['term']['cols'], h['term']['rows']); st = pyte.Stream(sc)
bad = re.compile(r'^\s*(current|weekly|extra)\s.*([●○]|\d+%|\$\d)')
n = hits = 0
for l in lines[1:]:
    e = json.loads(l); st.feed(e[2]); n += 1
    for row in sc.display:
        if bad.search(row):
            hits += 1
            if hits <= 5: print('event', n, repr(row.rstrip()))
            break
print('events', n, 'leaking states', hits)
