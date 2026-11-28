"""compose.py <hero|gif> <outdir>: cut design.cast + implementation.cast into one cast plus a caption timeline.

Segment times are idle-capped cast times (what agg plays). Events skipped between segments are replayed
with zero delay so the terminal state stays correct. Plan-usage meters are blanked in every event.
"""
import json, os, re, sys

# The full source recordings are not published; see README.md.
SRC = {'D': os.environ.get('DESIGN_CAST', 'raw/design.cast'), 'I': os.environ.get('IMPLEMENTATION_CAST', 'raw/implementation.cast')}
TAG = {'D': 'DESIGN · Sonnet 5.5', 'I': 'IMPLEMENT · Opus 5.5'}

def t(s):
    m, sec = s.split(':')
    return int(m) * 60 + float(sec)

# (cast, start, end, out_seconds, hold_seconds, caption). {real} = raw wall-clock length of start..end.
HERO = [
    ('card', 'title', 3.5),
    ('D', '0:33', '0:43', 3.5, 0, '/kk:design <issue> · loads its instructions before touching the issue'),
    ('D', '0:43', '1:01.5', 0.5, 2.5, 'Detects Go and asks to activate the Go profile', ['Activate the go profile']),
    ('D', '1:05', '2:28', 2.5, 0, 'Refinement questions · {real} → 2 s'),
    ('D', '2:28', '2:43', 2.5, 2.0, '/kk:chain-of-verification · 5 isolated agents check the net/http claims', ['running in parallel, each with no knowledge of my claims']),
    ('D', '2:43', '5:24', 3.0, 0, 'Claims confirmed → design.md, implementation.md, tasks.md · {real} → 3 s'),
    ('D', '5:38', '11:09', 4.0, 0, '/kk:review-design · Claude reviewer + Codex, independently · {real} → 4 s'),
    ('D', '11:09', '11:12', 0.3, 3.5, '12 findings · 4 found by both reviewers', ['I found 12 issues:', 'Corroborated: 4']),
    ('D', '12:15', '14:26', 3.0, 0.8, 'Each finding re-checked against the code · 12/12 valid, fixed, committed'),
    ('I', '0:18', '0:31', 2.5, 0, '/kk:implement Task 1 · loads its instructions'),
    ('I', '0:41', '0:53', 2.0, 0, 'Go profile guidance: concurrency, context, security, with Load-if rules'),
    ('I', '0:53', '3:34', 2.5, 0, 'Writes the code → /kk:test writes the tests'),
    ('I', '3:34', '9:53', 1.5, 0, 'A test hangs · diagnosed with a goroutine dump · {real} → 1.5 s'),
    ('I', '10:04', '10:25', 1.5, 2.5, 'Mutation check: injects a bug, the test must fail. It does.', ['--- FAIL: TestBlockedSubscriberDoesNotDelayOthers', 'The mutation was caught']),
    ('I', '10:49', '12:47', 3.5, 0, '/kk:review-code · Go review checklists → Claude reviewer + Codex'),
    ('I', '12:47', '19:32', 2.5, 0, 'Review round 1 · {real} → 2.5 s'),
    ('I', '19:32', '20:27.5', 1.5, 2.0, 'Fixes the findings · 5 new mutations, all killed', ['All five mutations are caught.']),
    ('I', '20:28', '23:28', 1.5, 2.5, 'Round 2: Codex finds a semaphore leak the fix introduced', ['new defect I introduced', 'Semaphore leak.']),
    ('I', '23:28', '25:10', 0.8, 2.2, 'Found by both reviewers independently → fixed and re-verified', ['Both reviewers independently found the slot leak']),
    ('I', '25:10', '27:21', 0.8, 3.2, 'The only decisions it escalates to you', ['design.md assumption 5 says redirects fail permanently.']),
    ('I', '27:21', '29:23', 1.5, 2.0, 'Task 1 done · committed · draft PR #2 · 31 min of real time', ['The draft PR is open: https://github.com/serpro69/agentstakk-demo/pull/2']),
    ('card', 'end', 4.0),
]
GIF = [
    ('D', '0:00', '2:43', 0, 2.0, 'DESIGN · 5 agents verify the claims', ['running in parallel, each with no knowledge of my claims']),
    ('D', '2:43', '11:12', 0, 2.0, 'DESIGN REVIEW · 12 findings, 4 corroborated', ['I found 12 issues:', 'Corroborated: 4']),
    ('I', '0:00', '10:25', 0, 2.0, 'IMPLEMENT + TEST · mutation caught', ['The mutation was caught']),
    ('I', '10:25', '23:28', 0, 2.0, 'CODE REVIEW · Codex finds a leak', ['new defect I introduced', 'Semaphore leak.']),
    ('I', '23:28', '25:10', 0, 2.0, 'BOTH REVIEWERS AGREE · fixed', ['Both reviewers independently found the slot leak']),
    ('I', '25:10', '29:23', 0, 2.0, 'DRAFT PR · task done', ['The draft PR is open: https://github.com/serpro69/agentstakk-demo/pull/2']),
]

ESC = re.compile(r'\x1b(?:\[[0-9;?<>=]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[()][0-9A-Za-z]|[=>78cDEHMNOZ])')
VISIBLE = [re.compile(r'[●○]{2,}'), re.compile(r'\d{1,3}%(?= ⟳)'), re.compile(r'\$\d+\.\d\d/\$\d+\.\d\d')]
def blank(s):
    """Blank meter glyphs, percentages and spend in the visible text; escape sequences count as zero-width."""
    if not any(c in s for c in '●○%$'):
        return s
    chars, idx, pos = [], [], 0          # visible chars and their offsets in s
    for m in ESC.finditer(s):
        for i in range(pos, m.start()): chars.append(s[i]); idx.append(i)
        pos = m.end()
    for i in range(pos, len(s)): chars.append(s[i]); idx.append(i)
    vis = ''.join(chars); kill = set()
    for rx in VISIBLE:
        for m in rx.finditer(vis): kill.update(idx[m.start():m.end()])
    if not kill:
        return s
    return ''.join(' ' if i in kill else c for i, c in enumerate(s))

# Private strings to blank (one per line), kept next to the unpublished source recordings.
_private = os.environ.get('PRIVATE_STRINGS', 'raw/private-strings.txt')
_words = [w.strip() for w in open(_private)] if os.path.exists(_private) else []
PRIVATE = re.compile('|'.join(map(re.escape, filter(None, _words))) or r'(?!)')
OSC_TITLE = re.compile(r'\x1b\][0127];[^\x07\x1b]*(?:\x07|\x1b\\)')   # window title / cwd reports carry user@host
def sanitize(s):
    """Blank private strings such as shell-prompt context (same width, so cursor maths is unchanged) and invisible title sequences."""
    return OSC_TITLE.sub('', PRIVATE.sub(lambda m: ' ' * len(m.group(0)), s))

METER_ROW = re.compile(r'^\s{0,4}(current|weekly|extra)\b')
PARTIAL = re.compile(r'\x1b(?:\[[0-9;?<>=]*[ -/]*|\][^\x07\x1b]*)?$')
BG = {'black': 40, 'red': 41, 'green': 42, 'brown': 43, 'blue': 44, 'magenta': 45, 'cyan': 46, 'white': 47}

def scrub_sequence(screen):
    """Erase meter values the emulator shows after an event; returns '' or an escape sequence to append."""
    rows = [y for y, row in enumerate(screen.display) if METER_ROW.match(row) and row[10:].strip()]
    if not rows:
        return ''
    c = screen.cursor
    if c.x >= screen.columns:
        raise SystemExit('meter scrub needed while cursor is in pending-wrap state; handle this case')
    bg = c.attrs.bg
    seq = '' if bg == 'default' else '\x1b[49m'
    seq += ''.join('\x1b[%d;11H\x1b[K' % (y + 1) for y in rows)
    seq += '\x1b[%d;%dH' % (c.y + 1, c.x + 1)
    if bg != 'default':
        seq += '\x1b[%dm' % BG[bg] if bg in BG else '\x1b[48;2;%d;%d;%dm' % tuple(int(bg[i:i + 2], 16) for i in (0, 2, 4))
    return seq

def load(path):
    import pyte
    lines = open(path).read().splitlines()
    h = json.loads(lines[0]); lim = h.get('idle_time_limit', 1e9)
    screen = pyte.Screen(h['term']['cols'], h['term']['rows']); stream = pyte.Stream(screen)
    cap = raw = 0.0; ev = []; carry = ''
    for l in lines[1:]:
        try: e = json.loads(l)
        except ValueError: continue
        cap += min(e[0], lim); raw += e[0]
        if e[1] != 'o': continue
        data = carry + e[2]
        m = PARTIAL.search(data)            # keep escape sequences whole so appended scrubs can't split them
        carry = data[m.start():] if m else ''
        data = blank(data[:m.start()] if m else data).replace('\u00a0', ' ')  # agg draws NBSP as a stray glyph
        data = sanitize(data)
        stream.feed(data)
        fix = scrub_sequence(screen)
        if fix:
            stream.feed(fix)
        ev.append((cap, raw, data + fix))
    return h, ev

def card(kind, cols=120, rows=34):
    M, B, D, R = '\x1b[38;2;203;166;247m', '\x1b[1m', '\x1b[38;2;166;173;200m', '\x1b[0m'
    if kind == 'title':
        lines = [(B + M, 'Agentstakk'), (R, 'An A-SDLC (Agentic Software Development Lifecycle) for Claude Code and Codex'), ('', ''),
                 (D, 'One real run on a Go webhook relay: GitHub issue → design → reviewed draft PR'),
                 (D, 'Sped up and condensed · captions show real elapsed time')]
    else:
        lines = [(B + M, 'Agentstakk'), (R, 'github.com/serpro69/agentstakk'), ('', ''),
                 (D, 'The PR from this run, with every review round recorded:'),
                 (D, 'github.com/serpro69/agentstakk-demo/pull/2')]
    top = (rows - len(lines)) // 2
    out = '\x1b[?25l\x1b[2J'
    for i, (style, text) in enumerate(lines):
        out += '\x1b[%d;%dH%s%s%s' % (top + i + 1, max(1, (cols - len(text)) // 2 + 1), style, text, R)
    return out

# agg geometry at --font-size 16, line height 1.4: 9.6 px cells, one cell of side padding, half a line on top.
CELL_W, CELL_H, PAD_X, PAD_Y = 9.6, 22.4, 9.6, 11.2

def locate(out, holds, header):
    """Pixel boxes for each highlight phrase, found in the emulator state at the start of its hold."""
    import pyte
    screen = pyte.Screen(header['term']['cols'], header['term']['rows']); stream = pyte.Stream(screen)
    boxes, i = [], 0
    for a, b, phrases in holds:
        while i < len(out) and out[i][0] <= a + 1e-6:
            stream.feed(out[i][1]); i += 1
        for n, phrase in enumerate(phrases):
            for y in range(screen.lines):
                cells = [screen.buffer[y][x].data for x in range(screen.columns)]
                text = ''.join(c if c else '\0' for c in cells)   # keep one entry per column
                x = text.find(phrase)
                if x >= 0:
                    break
            else:
                raise SystemExit('highlight phrase not on screen at %.2f s: %r' % (a, phrase))
            boxes.append({'start': round(a + 0.3 * n, 2), 'end': round(b, 2),
                          'x': round(PAD_X + x * CELL_W - 2), 'y': round(PAD_Y + y * CELL_H + 1),
                          'w': round(len(phrase) * CELL_W + 4), 'h': round(CELL_H - 2)})
    return boxes

def fmt_real(sec):
    return '%d s' % round(sec) if sec < 90 else '%.1f min' % (sec / 60) if sec < 600 else '%d min' % round(sec / 60)

def main():
    which, outdir = sys.argv[1], sys.argv[2]
    spec = HERO if which == 'hero' else GIF
    casts = {k: load(v) for k, v in SRC.items()}
    header = dict(casts['D'][0]); header['idle_time_limit'] = 30; header.pop('timestamp', None)
    out = []            # (absolute output time, data)
    caps = []           # (start, end, tag, text)
    holds = []          # (hold start, hold end, phrases to highlight)
    now = 0.0
    cur, pos = None, 0  # current cast key and index of next unplayed event
    for seg in spec:
        if seg[0] == 'card':
            out.append((now, card(seg[1]))); now += seg[2]; cur = None
            continue
        key, s, e, dur, hold, cap = seg[:6]
        marks = seg[6] if len(seg) > 6 else []
        s, e = t(s), t(e)
        ev = casts[key][1]
        if cur != key:
            out.append((now, '\x1bc')); cur, pos = key, 0
        while pos < len(ev) and ev[pos][0] < s:      # replay skipped events instantly
            out.append((now, ev[pos][2])); pos += 1
        k = dur / (e - s) if e > s else 0
        raw0 = ev[pos][1] if pos < len(ev) else 0
        start = now; raw1 = raw0
        while pos < len(ev) and ev[pos][0] < e:
            out.append((now + (ev[pos][0] - s) * k, ev[pos][2])); raw1 = ev[pos][1]; pos += 1
        if marks:
            holds.append((start + dur, start + dur + hold, marks))
        now += dur + hold
        real = raw1 - raw0
        tag = TAG[key] if which == 'hero' else ''
        caps.append((round(start, 2), round(now, 2), tag, cap.replace('{real}', fmt_real(real))))
        print('%s %6.1f-%6.1f  real %6.0fs  out %4.1f+%3.1f  x%-6.0f %s' % (key, s, e, real, dur, hold, real / dur if dur else 0, caps[-1][3]), file=sys.stderr)
    out.append((now, '\x1b[?25l'))                  # end marker (agg drops empty events) so the final hold renders
    with open('%s/%s.cast' % (outdir, which), 'w') as f:
        f.write(json.dumps(header) + '\n'); last = 0.0
        for at, data in out:
            f.write(json.dumps([round(at - last, 6), 'o', data], ensure_ascii=False) + '\n'); last = at
    json.dump(caps, open('%s/%s-captions.json' % (outdir, which), 'w'), ensure_ascii=False, indent=1)
    json.dump(locate(out, holds, header), open('%s/%s-highlights.json' % (outdir, which), 'w'), indent=1)
    print('total %.1f s' % now, file=sys.stderr)

main()
