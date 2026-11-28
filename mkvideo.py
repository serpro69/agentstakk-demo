"""mkvideo.py <hero|gif>: out/<name>.gif + captions + highlights -> out/hero.mp4 (caption bar) or out/loop.gif (stage labels)."""
import json, os, subprocess, sys

name = sys.argv[1]
os.chdir(os.path.dirname(os.path.abspath(__file__)))
FONTS = os.environ.get('CAPTION_FONT_DIR', os.path.expanduser('~/.local/share/fonts/jetbrains-mono/ttf'))
REG = os.path.join(FONTS, 'JetBrainsMono-Regular.ttf')
BOLD = os.path.join(FONTS, 'JetBrainsMono-Bold.ttf')
ACCENT = {'DESIGN': '0xcba6f7', 'IMPLEMENT': '0x89b4fa'}
MARK = '0xe0af68'   # --tn-yellow, the Explore page highlight
CRF = os.environ.get('CRF', '18')
BAR = 88 if name == 'hero' else 96

caps = json.load(open('out/%s-captions.json' % name))
os.makedirs('out/cap', exist_ok=True)
FPS = os.environ.get('FPS', '30')
filters = ['[0:v]fps=' + FPS + ',pad=w=ceil(iw/2)*2:h=ih+%d:x=0:y=0:color=0x181825[v0]' % BAR]
first, last = caps[0][0], caps[-1][1]
cur = 'v0'
for i, m in enumerate(json.load(open('out/%s-highlights.json' % name))):
    on = "enable='between(t,%.2f,%.2f)'" % (m['start'], m['end'])
    sweep = "'max(1,%d*clip((t-%.2f)/0.6,0,1))'" % (m['w'], m['start'] + 0.1)
    alpha = '0.28' if name == 'hero' else '0.5'   # GIF blends in RGB, so the same alpha reads much duller than in the YUV MP4
    filters.append('[%s]drawbox=x=%d:y=%d:w=%s:h=%d:color=%s@%s:t=fill:%s[m%da]' % (cur, m['x'], m['y'], sweep, m['h'], MARK, alpha, on, i))
    filters.append('[m%da]drawbox=x=%d:y=%d:w=%d:h=2:color=%s:t=fill:%s[m%db]' % (i, m['x'], m['y'] + m['h'] - 2, m['w'], MARK, on, i))
    cur = 'm%db' % i
def draw(src, dst, fontfile, size, color, textfile, x, y, a, b):
    filters.append("[%s]drawtext=fontfile=%s:textfile=%s:fontsize=%d:fontcolor=%s:x=%s:y=%s:enable='between(t,%.2f,%.2f)'[%s]"
                   % (src, fontfile, textfile, size, color, x, y, a, b, dst))
for i, (a, b, tag, text) in enumerate(caps):
    for kind, content in (('tag', tag), ('txt', text)):
        open('out/cap/%s-%02d-%s.txt' % (name, i, kind), 'w').write(content)
    if name == 'hero':
        nxt = 'c%da' % i
        draw(cur, nxt, BOLD, 17, ACCENT[tag.split()[0]], 'out/cap/%s-%02d-tag.txt' % (name, i), 24, 'h-%d+14' % BAR, a, b)
        cur, nxt = nxt, 'c%db' % i
        draw(cur, nxt, REG, 23, '0xcdd6f4', 'out/cap/%s-%02d-txt.txt' % (name, i), 24, 'h-%d+44' % BAR, a, b)
    else:   # gif: step counter + stage label, large enough to read at README width
        open('out/cap/%s-%02d-tag.txt' % (name, i), 'w').write('%d/%d' % (i + 1, len(caps)))
        nxt = 'c%da' % i
        draw(cur, nxt, BOLD, 30, '0xcba6f7' if i < 2 else '0x89b4fa', 'out/cap/%s-%02d-tag.txt' % (name, i), 24, 'h-%d+14' % BAR, a, b)
        cur, nxt = nxt, 'c%db' % i
        draw(cur, nxt, BOLD, 30, '0xcdd6f4', 'out/cap/%s-%02d-txt.txt' % (name, i), 104, 'h-%d+14' % BAR, a, b)
    cur = nxt
open('out/cap/%s-sped.txt' % name, 'w').write('▶▶ sped up · real elapsed times shown' if name == 'hero' else 'agentstakk · one real run, sped up')
draw(cur, 'out', REG, 15 if name == 'hero' else 17, '0x7f849c', 'out/cap/%s-sped.txt' % name, 'w-tw-24' if name == 'hero' else 104, 'h-%d+16' % BAR if name == 'hero' else 'h-%d+60' % BAR, first, last)
open('out/%s.filter' % name, 'w').write(';\n'.join(filters))
if name == 'hero':
    subprocess.run(['ffmpeg', '-y', '-v', 'error', '-i', 'out/hero.gif', '-filter_complex_script', 'out/hero.filter',
                    '-map', '[out]', '-c:v', 'libx264', '-preset', 'slow', '-crf', CRF, '-pix_fmt', 'yuv420p',
                    '-movflags', '+faststart', 'out/hero.mp4'], check=True)
else:
    filters[-1] = filters[-1][:-len('[out]')] + '[lab]'
    filters.append('[lab]fps=15,split[x][y];[x]drawbox=x=0:y=0:w=iw:h=ih/4:color=' + MARK + '@0.5:t=fill,palettegen=max_colors=256:stats_mode=full[p];[y][p]paletteuse=dither=none:diff_mode=rectangle[out]')
    open('out/gif.filter', 'w').write(';\n'.join(filters))
    subprocess.run(['ffmpeg', '-y', '-v', 'error', '-i', 'out/gif.gif', '-filter_complex_script', 'out/gif.filter',
                    '-map', '[out]', '-loop', '0', 'out/loop.gif'], check=True)
