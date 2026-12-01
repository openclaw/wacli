"""Banner and social-preview HTML in the better-tg-cli style: mono, thin grid, one accent (WhatsApp green)."""
from gen import mark, N, C

GREEN_DARK, GREEN_LIGHT = '#25D366', '#128C4A'


def banner(theme, w, h, word, tag, ms, gap):
    dark = theme == 'dark'
    bg, fg = ('#000', '#fff') if dark else ('#fff', '#000')
    accent = GREEN_DARK if dark else GREEN_LIGHT
    lines = ''.join(f'<rect x="{x}" y="0" width="2" height="{h}"/>' for x in range(int(w * 0.58), w, 14))
    return f'''<!doctype html><html><head><meta charset="utf-8">
<link href="https://fonts.googleapis.com/css2?family=Geist:wght@300;400&display=block" rel="stylesheet">
<style>
html,body{{margin:0;background:{bg}}}
.b{{position:relative;width:{w}px;height:{h}px;overflow:hidden;background:{bg};font-family:Geist,sans-serif;color:{fg}}}
.g{{position:absolute;inset:0;opacity:{0.16 if dark else 0.09};
  -webkit-mask-image:linear-gradient(90deg,transparent 0%,#000 55%),linear-gradient(0deg,transparent,#000 30%,#000 70%,transparent);
  -webkit-mask-composite:source-in}}
.c{{position:absolute;inset:0;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:{gap}px}}
.row{{display:flex;align-items:center;gap:{ms*0.4:.0f}px}}
.w{{font-size:{word}px;font-weight:300;letter-spacing:2px;line-height:1}}
.w i{{font-style:normal;color:{accent}}}
.t{{font-size:{tag}px;font-weight:400;letter-spacing:-0.5px}}
</style></head><body><div class="b">
<svg class="g" width="{w}" height="{h}" fill="{fg}">{lines}</svg>
<div class="c"><div class="row">
<svg width="{ms}" height="{ms}" viewBox="0 0 {N*C} {N*C}" shape-rendering="crispEdges">{mark(fg)}</svg>
<div class="w">BETTER-WA-CLI<i>.</i></div></div>
<div class="t">WhatsApp for your terminal and your AI agents</div></div></div></body></html>'''


def hero(theme, w=2400, h=860):
    """README banner: the wordmark and install line on the left, CLI output on the right."""
    dark = theme == 'dark'
    bg, fg, dim = ('#000', '#fff', '#8a8a8a') if dark else ('#fff', '#000', '#6b6b6b')
    term_bg, term_bd, term_fg, term_dim = ('#0b0b0b', '#262626', '#ededed', '#7a7a7a') if dark else ('#fafafa', '#e4e4e4', '#161616', '#8a8a8a')
    accent = GREEN_DARK if dark else GREEN_LIGHT
    ok = '#3fb950' if dark else '#1a7f37'
    lines = ''.join(f'<rect x="{x}" y="0" width="2" height="{h}"/>' for x in range(0, w, 16))
    P = f'<span style="color:{term_dim}">$</span> '
    D = lambda t: f'<span style="color:{term_dim}">{t}</span>'
    A = lambda t: f'<span style="color:{accent}">{t}</span>'
    G = lambda t: f'<span style="color:{ok}">{t}</span>'
    term = '<br>'.join([
        P + 'wacli inbox --limit 2 --per-chat 1',
        '== Alice ' + A('(2 unread)') + ' ' + D('15551234567@s.whatsapp.net'),
        '&nbsp;&nbsp;' + D('11-30 18:02') + '&nbsp; Alice: see you at 7?',
        '== Book club ' + A('(5 unread)') + ' ' + D('120363…@g.us'),
        '&nbsp;&nbsp;' + D('11-30 17:40') + '&nbsp; Bob: chapter 3 by friday',
        '&nbsp;',
        P + 'wacli write-access',
        'write mode: ' + A('ask'),
        P + "wacli send text --to 15551234567@s.whatsapp.net --message 'on my way'",
        D('[you press «Отправить» in the dialog]'),
        G('Sent to 15551234567@s.whatsapp.net (id 3EB0A1…)'),
    ])
    return f'''<!doctype html><html><head><meta charset="utf-8">
<link href="https://fonts.googleapis.com/css2?family=Geist:wght@300;400;500&family=Geist+Mono:wght@400&display=block" rel="stylesheet">
<style>
html,body{{margin:0;background:{bg}}}
.b{{position:relative;width:{w}px;height:{h}px;overflow:hidden;background:{bg};font-family:Geist,sans-serif;color:{fg}}}
.g{{position:absolute;inset:0;opacity:{0.13 if dark else 0.07};
  -webkit-mask-image:radial-gradient(ellipse 70% 90% at 72% 50%,#000 0%,transparent 75%)}}
.l{{position:absolute;left:150px;top:0;bottom:0;width:820px;display:flex;flex-direction:column;justify-content:center;gap:44px}}
.row{{display:flex;align-items:center;gap:30px}}
.w{{font-size:76px;font-weight:300;letter-spacing:2px;line-height:1}}
.w i{{font-style:normal;color:{accent}}}
.t{{font-size:50px;font-weight:400;letter-spacing:-0.8px;line-height:1.15}}
.f{{font-size:30px;color:{dim};letter-spacing:0.2px}}
.i{{align-self:flex-start;font-family:'Geist Mono',monospace;font-size:28px;padding:18px 26px;border:1.5px solid {term_bd};border-radius:12px;background:{term_bg};color:{term_fg}}}
.i span{{color:{term_dim}}}
.term{{position:absolute;right:130px;top:50%;transform:translateY(-50%);width:1180px;border:1.5px solid {term_bd};border-radius:18px;background:{term_bg};
  box-shadow:0 40px 120px rgba(0,0,0,{0.6 if dark else 0.10})}}
.bar{{height:58px;border-bottom:1.5px solid {term_bd};display:flex;align-items:center;gap:14px;padding:0 24px}}
.bar i{{width:16px;height:16px;border-radius:50%;background:{term_bd}}}
.bar b{{margin-left:auto;margin-right:auto;transform:translateX(-40px);font:400 22px 'Geist Mono',monospace;color:{term_dim}}}
.out{{padding:34px 40px 40px;font-family:'Geist Mono',monospace;font-size:23px;line-height:1.62;color:{term_fg};white-space:nowrap;overflow:hidden}}
</style></head><body><div class="b">
<svg class="g" width="{w}" height="{h}" fill="{fg}">{lines}</svg>
<div class="l">
  <div class="row"><svg width="78" height="78" viewBox="0 0 {N*C} {N*C}" shape-rendering="crispEdges">{mark(fg)}</svg>
  <div class="w">BETTER-WA-CLI<i>.</i></div></div>
  <div class="t">WhatsApp for your terminal<br>and your AI agents</div>
  <div class="f">Your own account · you approve every send</div>
  <div class="i"><span>$</span> wacli onboard</div>
</div>
<div class="term"><div class="bar"><i></i><i></i><i></i><b>wacli</b></div><div class="out">{term}</div></div>
</div></body></html>'''


if __name__ == '__main__':
    for t in ('dark', 'light'):
        open(f'banner-{t}.html', 'w').write(hero(t))
    open('social.html', 'w').write(banner('dark', 1280, 640, 64, 34, 60, 56))
