"""screen.py <cast> <t1> [t2 ...]: dump the terminal screen at idle-capped playback times (m:ss or seconds)."""
import json, sys
import pyte

cast = sys.argv[1]
def parse(s):
    if ':' in s:
        m, sec = s.split(':')
        return int(m) * 60 + float(sec)
    return float(s)
targets = sorted(parse(a) for a in sys.argv[2:])

lines = open(cast).read().splitlines()
h = json.loads(lines[0])
cols, rows = h['term']['cols'], h['term']['rows']
lim = h.get('idle_time_limit', 1e9)
screen = pyte.Screen(cols, rows)
stream = pyte.Stream(screen)
cap = 0.0
ti = 0
def dump(t):
    print('=' * 20, 'cap %d:%04.1f' % (t // 60, t % 60), '=' * 20)
    for row in screen.display:
        print(row.rstrip())
for l in lines[1:]:
    try:
        e = json.loads(l)
    except ValueError:
        continue
    nxt = cap + min(e[0], lim)
    while ti < len(targets) and targets[ti] < nxt:
        dump(targets[ti]); ti += 1
    cap = nxt
    if e[1] == 'o':
        stream.feed(e[2])
    elif e[1] == 'r':
        c, r = e[2].split('x'); screen.resize(int(r), int(c))
while ti < len(targets):
    dump(targets[ti]); ti += 1
print('END cap total %.1f s' % cap, file=sys.stderr)
