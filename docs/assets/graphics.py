# Draws the README graphics (roadmap and architecture, light and dark).
# Usage: python3 docs/assets/graphics.py docs/assets
import sys
T = {
 "light": dict(bg1="#fdfaf3", bg2="#f4ead6", grid="#c99a45", gridop=".18", ring=".09",
   card1="#ffffff", card2="#fffaf1", cardline="#ecdcbc", panel1="#f8eedb", panel2="#fdf8ee",
   gold="#c99a45", deep="#8e6522", light="#dcb768", title="#241d16", sub="#6b5a3e", faint="#b9a27a",
   pill="#f3e6c8", on="#fff", shadow=".13", tile="#fff", tileline="#e2cfa6", line="#d9c39a"),
 "dark": dict(bg1="#1f1a16", bg2="#14110e", grid="#c99a45", gridop=".10", ring=".07",
   card1="#2a241e", card2="#221d18", cardline="#3d3227", panel1="#34291e", panel2="#2a221a",
   gold="#c99a45", deep="#dcb768", light="#e6c47e", title="#f1e8d6", sub="#ad9f88", faint="#7d6d55",
   pill="#3b3024", on="#1b1714", shadow=".55", tile="#2e261e", tileline="#4d3f2f", line="#5a4934"),
}
LOGO = ('<circle cx="16" cy="16" r="13.6" fill="none" stroke="{g}" stroke-width="1.8"/>'
  '<circle cx="16" cy="16" r="8.4" fill="none" stroke="{g}" stroke-width="2.6"/>'
  + "".join(f'<circle cx="{x}" cy="{y}" r="1.15" fill="{{g}}"/>' for x,y in
    [(16,4.8),(23.92,8.08),(27.2,16),(23.92,23.92),(16,27.2),(8.08,23.92),(4.8,16),(8.08,8.08)])
  + '<path d="M12.2 15.2a4.2 4.2 0 0 1 3-3" fill="none" stroke="{g}" stroke-width="1.6" stroke-linecap="round"/>')
CARDS = [
 ("today", "Docktrine today", "Shipped", "Deploy to your own Docker nodes",
  ["Apps and Compose stacks", "Nodes over SSH", "Zero-downtime deploys", "Backups, shells and MCP"]),
 ("lb", "Load balancer", "Built", "TCP · UDP · HTTP, routed by rules",
  ["Routes mapped from your apps", "Replicas and failover", "WireGuard between nodes", "Replaces Nginx Proxy Manager"]),
 ("db", "Managed databases", "Planned", "Like RDS, on your own nodes",
  ["Replicas across nodes", "Snapshots and restores", "Stable hostnames", "Config and tuning in the UI"]),
 ("blob", "Blob storage", "Planned", "S3-style storage on your nodes",
  ["S3-compatible API", "Sharded across nodes", "Replication and self-repair", "Built to never lose data"]),
 ("cdn", "Static hosting", "Planned", "Like CloudFront, on your nodes",
  ["Sites served from blob storage", "Cached on every edge", "Atomic deploys, rollbacks", "Previews per branch"]),
 ("queue", "Compute queue", "Planned", "Jobs on any node with room",
  ["Jobs, fan-out and schedules", "Runs on spare machines", "Retried when a node drops", "Submitted by apps or MCP"]),
]
N = len(CARDS)
X0, GAP = 40, 24
CW = 263
W, H = 2*X0 + N*CW + (N-1)*GAP, 600
CY, CH = 214, 352
TL = 178

def cyl(cx, top, rx, ry, h, c, fill, sw=2):
    return (f'<path d="M{cx-rx} {top}v{h}a{rx} {ry} 0 0 0 {2*rx} 0v-{h}" fill="{fill}" stroke="{c["gold"]}" stroke-width="{sw}"/>'
            f'<ellipse cx="{cx}" cy="{top}" rx="{rx}" ry="{ry}" fill="{c["panel1"]}" stroke="{c["gold"]}" stroke-width="{sw}"/>'
            f'<path d="M{cx-rx} {top+h/2}a{rx} {ry} 0 0 0 {2*rx} 0" fill="none" stroke="{c["gold"]}" stroke-width="{sw*.7}" opacity=".6"/>')

def flow(d, c, dur="1.6s", w=2):
    return (f'<path d="{d}" fill="none" stroke="{c["line"]}" stroke-width="{w}" stroke-linecap="round"/>'
            f'<path d="{d}" fill="none" stroke="{c["gold"]}" stroke-width="{w}" stroke-linecap="round" stroke-dasharray="4 10">'
            f'<animate attributeName="stroke-dashoffset" from="28" to="0" dur="{dur}" repeatCount="indefinite"/></path>')

def check(cx, cy, r, c):
    return (f'<circle cx="{cx}" cy="{cy}" r="{r}" fill="{c["gold"]}"/>'
            f'<path d="M{cx-r*.45} {cy}l{r*.32} {r*.32}l{r*.6} -{r*.62}" fill="none" stroke="{c["on"]}" stroke-width="{max(1.6,r*.28)}" stroke-linecap="round" stroke-linejoin="round"/>')

def illo(kind, px, py, pw, ph, c):
    cx, cy = px + pw/2, py + ph/2 + 14
    o = []
    if kind == "today":
        # three app containers deployed onto a node
        for i in range(3):
            x = cx - 84 + i*60
            o.append(f'<rect x="{x}" y="{cy-30}" width="48" height="32" rx="7" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
            o.append(f'<path d="M{x+10} {cy-19}h20M{x+10} {cy-11}h13" stroke="{c["faint"]}" stroke-width="2.5" stroke-linecap="round"/>')
            o.append(check(x+44, cy-30, 7, c))
            o.append(f'<path d="M{x+24} {cy+2}V{cy+14}" stroke="{c["gold"]}" stroke-width="2"/>')
        o.append(f'<rect x="{cx-92}" y="{cy+14}" width="184" height="18" rx="6" fill="{c["gold"]}"/>')
        for i in range(3):
            o.append(f'<circle cx="{cx-78+i*8}" cy="{cy+23}" r="2.2" fill="{c["on"]}" opacity=".8"/>')
        o.append(f'<path d="M{cx+40} {cy+23}h40" stroke="{c["on"]}" stroke-width="2" stroke-linecap="round" opacity=".55"/>')
    elif kind == "lb":
        lx = cx - 12
        # sources
        for dy in (-22, 0, 22):
            o.append(flow(f"M{px+20} {cy+dy}C{px+50} {cy+dy} {lx-36} {cy} {lx-18} {cy}", c, "1.4s"))
            o.append(f'<circle cx="{px+18}" cy="{cy+dy}" r="4" fill="{c["faint"]}"/>')
        # targets
        for dy in (-30, 0, 30):
            o.append(flow(f"M{lx+18} {cy}C{lx+40} {cy} {lx+44} {cy+dy} {px+pw-62} {cy+dy}", c, "1.4s"))
            o.append(f'<rect x="{px+pw-60}" y="{cy+dy-11}" width="40" height="22" rx="6" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
            o.append(f'<circle cx="{px+pw-49}" cy="{cy+dy}" r="3" fill="{c["gold"]}"/>')
            o.append(f'<path d="M{px+pw-41} {cy+dy}h13" stroke="{c["faint"]}" stroke-width="2.5" stroke-linecap="round"/>')
        o.append(f'<circle cx="{lx}" cy="{cy}" r="27" fill="{c["gold"]}" opacity=".16"><animate attributeName="r" values="22;30;22" dur="2.4s" repeatCount="indefinite"/></circle>')
        o.append(f'<rect x="{lx-19}" y="{cy-19}" width="38" height="38" rx="11" fill="{c["gold"]}" transform="rotate(45 {lx} {cy})"/>')
        o.append(f'<path d="M{lx-8} {cy}h16M{lx+3} {cy-5}l5 5l-5 5" fill="none" stroke="{c["on"]}" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/>')
    elif kind == "db":
        o.append(flow(f"M{cx-30} {cy-4}C{cx+2} {cy-4} {cx+10} {cy-26} {cx+38} {cy-26}", c, "1.8s"))
        o.append(flow(f"M{cx-30} {cy+8}C{cx+2} {cy+8} {cx+10} {cy+28} {cx+38} {cy+28}", c, "1.8s"))
        o.append(cyl(cx-58, cy-24, 26, 8, 48, c, c["gold"], 2))
        o.append(f'<ellipse cx="{cx-58}" cy="{cy-24}" rx="26" ry="8" fill="{c["light"]}" stroke="{c["gold"]}" stroke-width="2"/>')
        o.append(f'<path d="M{cx-84} {cy}a26 8 0 0 0 52 0" fill="none" stroke="{c["on"]}" stroke-width="1.6" opacity=".5"/>')
        for dy in (-26, 28):
            o.append(cyl(cx+58, cy+dy-12, 17, 5.5, 24, c, c["tile"], 1.8))
        # snapshot badge
        bx, by = cx-34, cy+30
        o.append(f'<circle cx="{bx}" cy="{by}" r="11" fill="{c["tile"]}" stroke="{c["gold"]}" stroke-width="1.8"/>')
        o.append(f'<path d="M{bx} {by-5}v5l3.5 2.5" fill="none" stroke="{c["gold"]}" stroke-width="1.8" stroke-linecap="round"/>')
    elif kind == "blob":
        # three nodes, shards replicated across them
        pattern = [[1,0,2,0,3,0],[0,1,0,3,2,0],[3,0,1,2,0,0]]
        tones = {0: None, 1: c["gold"], 2: c["light"], 3: c["deep"]}
        for n in range(3):
            nx = cx - 92 + n*64
            o.append(f'<rect x="{nx}" y="{cy-40}" width="56" height="78" rx="9" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
            o.append(f'<circle cx="{nx+10}" cy="{cy-30}" r="2.5" fill="{c["gold"]}"/>')
            o.append(f'<path d="M{nx+17} {cy-30}h16" stroke="{c["faint"]}" stroke-width="2.5" stroke-linecap="round"/>')
            for k, t in enumerate(pattern[n]):
                sx, sy = nx + 9 + (k%2)*20, cy - 18 + (k//2)*18
                if tones[t]:
                    o.append(f'<rect x="{sx}" y="{sy}" width="17" height="14" rx="3.5" fill="{tones[t]}"/>')
                else:
                    o.append(f'<rect x="{sx}" y="{sy}" width="17" height="14" rx="3.5" fill="none" stroke="{c["tileline"]}" stroke-width="1.3" stroke-dasharray="3 2.5"/>')
        o.append(flow(f"M{cx-36} {cy+46}H{cx+36}", c, "1.6s", 2))
    elif kind == "cdn":
        # origin bucket of shards, cached at three edges, served to visitors
        bx, bw = px+18, 54
        o.append(f'<rect x="{bx}" y="{cy-34}" width="{bw}" height="68" rx="9" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        for k, t in enumerate([c["gold"], c["light"], c["deep"], c["gold"], c["light"], None]):
            sx, sy = bx + 9 + (k%2)*19, cy - 24 + (k//2)*17
            if t:
                o.append(f'<rect x="{sx}" y="{sy}" width="16" height="13" rx="3.5" fill="{t}"/>')
            else:
                o.append(f'<rect x="{sx}" y="{sy}" width="16" height="13" rx="3.5" fill="none" stroke="{c["tileline"]}" stroke-width="1.3" stroke-dasharray="3 2.5"/>')
        ex = cx + 4
        for dy in (-30, 0, 30):
            o.append(flow(f"M{bx+bw+2} {cy}C{bx+bw+30} {cy} {ex-30} {cy+dy} {ex-4} {cy+dy}", c, "1.6s"))
            o.append(flow(f"M{ex+50} {cy+dy}H{px+pw-26}", c, "1s"))
            o.append(f'<rect x="{ex}" y="{cy+dy-12}" width="48" height="24" rx="6" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
            # a page with a folded corner, cached
            gx, gy = ex+9, cy+dy-7
            o.append(f'<path d="M{gx} {gy}h7l4 4v10h-11z" fill="{c["gold"]}"/>')
            o.append(f'<path d="M{ex+26} {cy+dy-3}h14M{ex+26} {cy+dy+4}h9" stroke="{c["faint"]}" stroke-width="2.3" stroke-linecap="round"/>')
            o.append(f'<circle cx="{px+pw-18}" cy="{cy+dy}" r="4" fill="{c["faint"]}"/>')
    elif kind == "queue":
        # a queue of jobs flowing to three nodes; the dashed one comes and goes
        qx = px+20
        for k, t in enumerate([c["light"], c["gold"], c["deep"], c["gold"]]):
            o.append(f'<rect x="{qx}" y="{cy-34+k*17}" width="44" height="13" rx="3.5" fill="{t}"/>')
        o.append(f'<path d="M{qx-6} {cy-40}V{cy+40}" stroke="{c["tileline"]}" stroke-width="2" stroke-linecap="round"/>')
        nx, nw = px+pw-86, 66
        for n, dy in enumerate((-30, 0, 30)):
            o.append(flow(f"M{qx+50} {cy}C{qx+78} {cy} {nx-30} {cy+dy} {nx-4} {cy+dy}", c, "1.4s"))
            dash = ' stroke-dasharray="4 3"' if n == 2 else ""
            o.append(f'<rect x="{nx}" y="{cy+dy-12}" width="{nw}" height="24" rx="6" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"{dash}/>')
            o.append(f'<circle cx="{nx+10}" cy="{cy+dy}" r="3" fill="{c["gold"]}"/>')
            o.append(f'<rect x="{nx+19}" y="{cy+dy-3}" width="38" height="6" rx="3" fill="{c["pill"]}"/>')
            o.append(f'<rect x="{nx+19}" y="{cy+dy-3}" width="10" height="6" rx="3" fill="{c["gold"]}"><animate attributeName="width" values="6;38;6" dur="{2.2+n*.7}s" repeatCount="indefinite"/></rect>')
        # requeue when the intermittent node drops
        o.append(flow(f"M{nx+12} {cy+43}C{nx+12} {cy+51} {qx+22} {cy+51} {qx+22} {cy+33}", c, "1.8s", 1.6))
    return "".join(o)

def svg(theme):
    c = T[theme]
    o = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" role="img" aria-labelledby="t d" font-family="system-ui, -apple-system, \'Segoe UI\', Roboto, sans-serif">',
     '<title id="t">Docktrine roadmap</title>',
     '<desc id="d">Shipped today: apps and Compose stacks, nodes over SSH, zero-downtime deploys, backups, shells and MCP. Milestone 1, built: a built-in TCP, UDP and HTTP load balancer that replaces Nginx Proxy Manager. Milestone 2: managed databases with replicas, snapshots and stable hostnames. Milestone 3: blob storage with an S3-compatible API, sharded and replicated across nodes. Milestone 4: static hosting served from blob storage and cached on every edge, like CloudFront. Milestone 5: a compute queue that runs jobs on any node with room and retries them when a node drops.</desc>',
     '<defs>',
     f'<linearGradient id="bg" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="{c["bg1"]}"/><stop offset="1" stop-color="{c["bg2"]}"/></linearGradient>',
     f'<linearGradient id="card" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{c["card1"]}"/><stop offset="1" stop-color="{c["card2"]}"/></linearGradient>',
     f'<linearGradient id="panel" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{c["panel1"]}"/><stop offset="1" stop-color="{c["panel2"]}"/></linearGradient>',
     f'<linearGradient id="hi" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="{c["light"]}"/><stop offset=".5" stop-color="{c["gold"]}"/><stop offset="1" stop-color="{c["deep"]}"/></linearGradient>',
     f'<linearGradient id="track" gradientUnits="userSpaceOnUse" x1="{X0+CW/2}" y1="0" x2="{X0+CW*1.5+GAP}" y2="0"><stop offset="0" stop-color="{c["deep"]}"/><stop offset="1" stop-color="{c["light"]}"/></linearGradient>',
     f'<pattern id="dots" width="22" height="22" patternUnits="userSpaceOnUse"><circle cx="2" cy="2" r="1.1" fill="{c["grid"]}" opacity="{c["gridop"]}"/></pattern>',
     f'<radialGradient id="glow" cx=".5" cy=".5" r=".5"><stop offset="0" stop-color="{c["gold"]}" stop-opacity=".35"/><stop offset="1" stop-color="{c["gold"]}" stop-opacity="0"/></radialGradient>',
     f'<filter id="sh" x="-20%" y="-20%" width="140%" height="150%"><feGaussianBlur in="SourceAlpha" stdDeviation="12"/><feOffset dy="8"/><feComponentTransfer><feFuncA type="linear" slope="{c["shadow"]}"/></feComponentTransfer><feMerge><feMergeNode/><feMergeNode in="SourceGraphic"/></feMerge></filter>',
     f'<filter id="glowf" x="-30%" y="-30%" width="160%" height="160%"><feGaussianBlur stdDeviation="14"/></filter>',
     f'<clipPath id="frame"><rect width="{W}" height="{H}" rx="22"/></clipPath>',
     '</defs>',
     '<g clip-path="url(#frame)">',
     f'<rect width="{W}" height="{H}" fill="url(#bg)"/>',
     f'<rect width="{W}" height="{H}" fill="url(#dots)"/>',
     # giant logo rings, top right
     f'<g transform="translate({W-250} -170) scale(13)" opacity="{c["ring"]}">{LOGO.format(g=c["gold"])}</g>',
     '</g>']
    # header
    o.append(f'<g transform="translate({X0} 34) scale(1.75)">{LOGO.format(g=c["gold"])}</g>')
    o.append(f'<text x="{X0+72}" y="66" font-size="30" font-weight="800" fill="{c["title"]}" letter-spacing="-.5">Docktrine <tspan fill="{c["gold"]}" font-weight="600">Roadmap</tspan></text>')
    o.append(f'<text x="{X0+73}" y="91" font-size="15" fill="{c["sub"]}">From deploying apps to running the whole platform, on your own nodes.</text>')
    # legend
    lx = W - X0
    items = [("Planned", "hollow"), ("Built", "next"), ("Shipped", "done")]
    for label, kind in items:
        tw = 7.6*len(label)
        o.append(f'<text x="{lx}" y="70" font-size="13" font-weight="600" fill="{c["sub"]}" text-anchor="end">{label}</text>')
        dx = lx - tw - 12
        if kind == "done": o.append(f'<circle cx="{dx}" cy="65.5" r="5.5" fill="{c["gold"]}"/>')
        elif kind == "next": o.append(f'<circle cx="{dx}" cy="65.5" r="5.5" fill="{c["bg1"]}" stroke="{c["gold"]}" stroke-width="3"/>')
        else: o.append(f'<circle cx="{dx}" cy="65.5" r="5" fill="none" stroke="{c["faint"]}" stroke-width="2"/>')
        lx = dx - 22
    # timeline
    xs = [X0 + i*(CW+GAP) + CW/2 for i in range(N)]
    o.append(f'<path d="M{xs[0]} {TL}H{xs[-1]}" stroke="{c["line"]}" stroke-width="3" stroke-dasharray="1 9" stroke-linecap="round"/>')
    o.append(f'<path d="M{xs[0]} {TL}H{xs[1]}" stroke="url(#track)" stroke-width="4" stroke-linecap="round"/>')
    labels = ["TODAY"] + [f"MILESTONE {i}" for i in range(1, N)]
    for i, x in enumerate(xs):
        col = c["gold"] if i < 2 else c["faint"]
        o.append(f'<text x="{x}" y="{TL-22}" font-size="12" font-weight="700" letter-spacing="2" fill="{col}" text-anchor="middle">{labels[i]}</text>')
        o.append(f'<path d="M{x} {TL+10}V{CY}" stroke="{col}" stroke-width="1.5" opacity=".45"/>')
        if i == 0:
            o.append(check(x, TL, 10, c))
        elif i == 1:
            o.append(f'<circle cx="{x}" cy="{TL}" r="10" fill="none" stroke="{c["gold"]}" stroke-width="2" opacity=".6"><animate attributeName="r" values="10;20" dur="2s" repeatCount="indefinite"/><animate attributeName="opacity" values=".6;0" dur="2s" repeatCount="indefinite"/></circle>')
            o.append(f'<circle cx="{x}" cy="{TL}" r="9" fill="{c["bg1"]}" stroke="{c["gold"]}" stroke-width="4"/>')
            o.append(f'<circle cx="{x}" cy="{TL}" r="3.5" fill="{c["gold"]}"/>')
        else:
            o.append(f'<circle cx="{x}" cy="{TL}" r="8" fill="{c["bg1"]}" stroke="{c["faint"]}" stroke-width="2.5"/>')
    # cards
    for i, (kind, title, status, tag, bullets) in enumerate(CARDS):
        x = X0 + i*(CW+GAP)
        if i == 1:
            o.append(f'<rect x="{x+10}" y="{CY+20}" width="{CW-20}" height="{CH-20}" rx="20" fill="{c["gold"]}" opacity=".35" filter="url(#glowf)"/>')
        o.append(f'<rect x="{x}" y="{CY}" width="{CW}" height="{CH}" rx="20" fill="url(#card)" stroke="{"url(#hi)" if i==1 else c["cardline"]}" stroke-width="{2 if i==1 else 1.2}" filter="url(#sh)"/>')
        px, py, pw, ph = x+14, CY+14, CW-28, 136
        o.append(f'<rect x="{px}" y="{py}" width="{pw}" height="{ph}" rx="13" fill="url(#panel)"/>')
        o.append(f'<rect x="{px}" y="{py}" width="{pw}" height="{ph}" rx="13" fill="url(#dots)" opacity=".8"/>')
        o.append(illo(kind, px, py, pw, ph, c))
        # pill
        pwid = 7.6*len(status) + 30
        pfill = c["gold"] if i < 2 else c["pill"]
        ptext = c["on"] if i < 2 else c["deep"]
        o.append(f'<rect x="{px+10}" y="{py+10}" width="{pwid}" height="24" rx="12" fill="{pfill}"/>')
        o.append(f'<circle cx="{px+22}" cy="{py+22}" r="3.2" fill="{ptext}"/>')
        o.append(f'<text x="{px+31}" y="{py+26.5}" font-size="12" font-weight="700" fill="{ptext}">{status}</text>')
        if i > 0:
            o.append(f'<text x="{px+pw-12}" y="{py+28}" font-size="15" font-weight="800" fill="{c["faint"]}" text-anchor="end" opacity=".7">0{i}</text>')
        tx = x + 22
        o.append(f'<text x="{tx}" y="{CY+182}" font-size="19" font-weight="750" fill="{c["title"]}" letter-spacing="-.2">{title}</text>')
        o.append(f'<text x="{tx}" y="{CY+205}" font-size="13.5" font-weight="600" fill="{c["gold"]}">{tag}</text>')
        o.append(f'<path d="M{tx} {CY+222}H{x+CW-22}" stroke="{c["cardline"]}" stroke-width="1.2"/>')
        for j, b in enumerate(bullets):
            by = CY + 250 + j*27
            if i == 0:
                o.append(check(tx+6, by-4.5, 6, c))
            else:
                o.append(f'<rect x="{tx+2.5}" y="{by-8}" width="7" height="7" rx="1.5" fill="none" stroke="{c["gold"]}" stroke-width="1.8" transform="rotate(45 {tx+6} {by-4.5})"/>')
            o.append(f'<text x="{tx+20}" y="{by}" font-size="14" fill="{c["sub"]}">{b}</text>')
    o.append("</svg>")
    return "\n".join(o) + "\n"

# ---------------------------------------------------------------- architecture
AW, AH = 1200, 660

def defs(c, W, H):
    return [
     '<defs>',
     f'<linearGradient id="bg" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="{c["bg1"]}"/><stop offset="1" stop-color="{c["bg2"]}"/></linearGradient>',
     f'<linearGradient id="card" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{c["card1"]}"/><stop offset="1" stop-color="{c["card2"]}"/></linearGradient>',
     f'<linearGradient id="panel" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{c["panel1"]}"/><stop offset="1" stop-color="{c["panel2"]}"/></linearGradient>',
     f'<linearGradient id="hi" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="{c["light"]}"/><stop offset=".5" stop-color="{c["gold"]}"/><stop offset="1" stop-color="{c["deep"]}"/></linearGradient>',
     f'<pattern id="dots" width="22" height="22" patternUnits="userSpaceOnUse"><circle cx="2" cy="2" r="1.1" fill="{c["grid"]}" opacity="{c["gridop"]}"/></pattern>',
     f'<filter id="sh" x="-20%" y="-20%" width="140%" height="150%"><feGaussianBlur in="SourceAlpha" stdDeviation="12"/><feOffset dy="8"/><feComponentTransfer><feFuncA type="linear" slope="{c["shadow"]}"/></feComponentTransfer><feMerge><feMergeNode/><feMergeNode in="SourceGraphic"/></feMerge></filter>',
     f'<filter id="glowf" x="-30%" y="-30%" width="160%" height="160%"><feGaussianBlur stdDeviation="14"/></filter>',
     f'<marker id="ah" viewBox="0 0 10 10" refX="7" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M1 1L8 5L1 9" fill="none" stroke="{c["gold"]}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></marker>',
     f'<clipPath id="frame"><rect width="{W}" height="{H}" rx="22"/></clipPath>',
     '</defs>',
     '<g clip-path="url(#frame)">',
     f'<rect width="{W}" height="{H}" fill="url(#bg)"/>',
     f'<rect width="{W}" height="{H}" fill="url(#dots)"/>',
     f'<g transform="translate({W-250} -170) scale(13)" opacity="{c["ring"]}">{LOGO.format(g=c["gold"])}</g>',
     '</g>']

def header(c, title, accent, subtitle):
    return [f'<g transform="translate(40 34) scale(1.75)">{LOGO.format(g=c["gold"])}</g>',
            f'<text x="112" y="66" font-size="30" font-weight="800" fill="{c["title"]}" letter-spacing="-.5">{title} <tspan fill="{c["gold"]}" font-weight="600">{accent}</tspan></text>',
            f'<text x="113" y="91" font-size="15" fill="{c["sub"]}">{subtitle}</text>']

def icon(kind, x, y, c):
    """48px icon tile at x,y."""
    g, on = c["gold"], c["on"]
    o = [f'<rect x="{x}" y="{y}" width="44" height="44" rx="12" fill="{c["pill"]}"/>']
    cx, cy = x+22, y+22
    st = f'fill="none" stroke="{c["deep"]}" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"'
    if kind == "laptop":
        o.append(f'<rect x="{cx-11}" y="{cy-9}" width="22" height="15" rx="2.5" {st}/><path d="M{cx-14} {cy+10}h28" {st}/><path d="M{cx-6} {cy-3}l3 2.5l-3 2.5M{cx+1} {cy+2}h5" {st}/>')
    elif kind == "registry":
        o.append(f'<path d="M{cx} {cy-12}l11 6v12l-11 6l-11-6v-12z" {st}/><path d="M{cx-11} {cy-6}l11 6l11-6M{cx} {cy}v12" {st}/>')
    elif kind == "globe":
        o.append(f'<circle cx="{cx}" cy="{cy}" r="11" {st}/><ellipse cx="{cx}" cy="{cy}" rx="4.5" ry="11" {st}/><path d="M{cx-11} {cy}h22" {st}/>')
    elif kind == "server":
        o.append(f'<rect x="{cx-11}" y="{cy-11}" width="22" height="9" rx="2.5" {st}/><rect x="{cx-11}" y="{cy+2}" width="22" height="9" rx="2.5" {st}/>'
                 f'<circle cx="{cx-6}" cy="{cy-6.5}" r="1.3" fill="{c["deep"]}"/><circle cx="{cx-6}" cy="{cy+6.5}" r="1.3" fill="{c["deep"]}"/>')
    elif kind == "logo":
        o.append(f'<g transform="translate({cx-13} {cy-13}) scale(.8125)">{LOGO.format(g=c["deep"])}</g>')
    return "".join(o)

def card(c, x, y, w, h, hi=False):
    o = []
    if hi:
        o.append(f'<rect x="{x+10}" y="{y+20}" width="{w-20}" height="{h-20}" rx="20" fill="{c["gold"]}" opacity=".3" filter="url(#glowf)"/>')
    o.append(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="20" fill="url(#card)" stroke="{"url(#hi)" if hi else c["cardline"]}" stroke-width="{2 if hi else 1.2}" filter="url(#sh)"/>')
    return o

def head(c, x, y, ic, title, tag):
    return [icon(ic, x, y, c),
            f'<text x="{x+58}" y="{y+19}" font-size="19" font-weight="750" fill="{c["title"]}" letter-spacing="-.2">{title}</text>',
            f'<text x="{x+58}" y="{y+39}" font-size="13.5" font-weight="600" fill="{c["gold"]}">{tag}</text>']

def tile(c, x, y, w, h, title, sub, dot=True):
    o = [f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="12" fill="url(#panel)" stroke="{c["tileline"]}" stroke-width="1.2"/>']
    tx = x + 16
    if dot:
        o.append(f'<circle cx="{x+18}" cy="{y+h/2-8}" r="4" fill="{c["gold"]}"/>'); tx = x + 30
    o.append(f'<text x="{tx}" y="{y+h/2-3}" font-size="14.5" font-weight="700" fill="{c["title"]}">{title}</text>')
    o.append(f'<text x="{x+16}" y="{y+h/2+16}" font-size="12.5" fill="{c["sub"]}">{sub}</text>')
    return o

def label(c, x, y, text, anchor="middle"):
    w = 6.9*len(text) + 20
    lx = x - w/2 if anchor == "middle" else (x if anchor == "start" else x - w)
    return [f'<rect x="{lx}" y="{y-12}" width="{w}" height="24" rx="12" fill="{c["card1"]}" stroke="{c["cardline"]}" stroke-width="1.2"/>',
            f'<text x="{lx+w/2}" y="{y+4.5}" font-size="12" font-weight="700" fill="{c["deep"]}" text-anchor="middle">{text}</text>']

def arrow(c, d, dur="1.6s"):
    return (f'<path d="{d}" fill="none" stroke="{c["line"]}" stroke-width="2.5" stroke-linecap="round" marker-end="url(#ah)"/>'
            f'<path d="{d}" fill="none" stroke="{c["gold"]}" stroke-width="2.5" stroke-linecap="round" stroke-dasharray="4 10">'
            f'<animate attributeName="stroke-dashoffset" from="28" to="0" dur="{dur}" repeatCount="indefinite"/></path>')

def architecture(theme):
    c = T[theme]
    o = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {AW} {AH}" role="img" aria-labelledby="t d" font-family="system-ui, -apple-system, \'Segoe UI\', Roboto, sans-serif">',
         '<title id="t">How Docktrine works</title>',
         '<desc id="d">The CLI on your machine or CI pushes images to a registry and calls the Docktrine server on the gateway over HTTPS with an API key. Docktrine deploys to each node over SSH, directly or through its private WireGuard network. Visitors reach the gateway over HTTPS, and Docktrine\'s load balancer forwards them to the node\'s Traefik ingress, which routes by hostname to app containers.</desc>']
    o += defs(c, AW, AH)
    o += header(c, "How Docktrine", "works", "One gateway drives every node over SSH or WireGuard. No agents, no exposed Docker ports.")
    # cards
    TOP, BOT = 140, 420
    o += card(c, 40, TOP, 260, 170)
    o += head(c, 62, TOP+22, "laptop", "Your machine / CI", "Where you ship from")
    o += tile(c, 62, TOP+86, 216, 62, "docktrine CLI", "docker buildx · deploy · logs")
    o += card(c, 440, TOP, 400, 200, hi=True)
    o += head(c, 462, TOP+22, "logo", "Gateway", "The control plane")
    o += tile(c, 462, TOP+86, 172, 92, "Docktrine", "API, web UI and MCP")
    o += tile(c, 646, TOP+86, 172, 92, "Load balancer", "Caddy · TLS certificates")
    o += card(c, 960, TOP, 200, 170)
    o += head(c, 982, TOP+22, "globe", "Visitors", "Your users")
    o += tile(c, 982, TOP+86, 156, 62, "app.example.com", "any hostname you add", dot=False)
    o += card(c, 40, BOT, 260, 200)
    o += head(c, 62, BOT+22, "registry", "Registry", "Images for every node")
    for k in range(3):
        bx = 62 + k*74
        o.append(f'<rect x="{bx}" y="{BOT+92}" width="64" height="84" rx="11" fill="url(#panel)" stroke="{c["tileline"]}" stroke-width="1.2"/>')
        o.append(f'<path d="M{bx+32} {BOT+110}l14 8v16l-14 8l-14-8v-16z" fill="{c["gold"] if k==0 else "none"}" stroke="{c["gold"]}" stroke-width="2" stroke-linejoin="round"/>')
        o.append(f'<path d="M{bx+20} {BOT+162}h24" stroke="{c["faint"]}" stroke-width="3" stroke-linecap="round"/>')
    o += card(c, 440, BOT, 720, 200)
    o += head(c, 462, BOT+22, "server", "Node", "Docker, over SSH or WireGuard · one of many")
    o += tile(c, 462, BOT+96, 200, 80, "Traefik ingress", "routes by hostname")
    for k in range(3):
        ax = 762 + k*128
        o += tile(c, ax, BOT+96, 112, 80, f"app-{'abc'[k]}", "container")
        o.append(check(ax+102, BOT+96, 8, c))
    o.append(arrow(c, f"M662 {BOT+136}H750", "1.4s"))
    o += label(c, 706, BOT+112, "hostname")
    # main arrows
    o.append(arrow(c, f"M300 {TOP+70}H428"))
    o += label(c, 370, TOP+46, "HTTPS · API key")
    o.append(arrow(c, f"M960 {TOP+70}H852"))
    o += label(c, 900, TOP+46, "HTTPS")
    o.append(arrow(c, f"M170 {TOP+170}V{BOT-12}"))
    o += label(c, 170, (TOP+170+BOT)/2 - 6, "push")
    o.append(arrow(c, f"M300 {BOT+100}H428"))
    o += label(c, 370, BOT+76, "pull")
    o.append(arrow(c, f"M548 {TOP+200}V{BOT-12}", "1.8s"))
    o += label(c, 548, (TOP+200+BOT)/2 - 6, "SSH · deploys")
    o.append(arrow(c, f"M732 {TOP+200}V{BOT-12}", "1.2s"))
    o += label(c, 732, (TOP+200+BOT)/2 - 6, "HTTP · traffic")
    o.append("</svg>")
    return "\n".join(o) + "\n"

if __name__ == "__main__":
    out = sys.argv[1] if len(sys.argv) > 1 else "."
    for name, fn in (("roadmap", svg), ("architecture", architecture)):
        open(f"{out}/{name}.svg", "w").write(fn("light"))
        open(f"{out}/{name}-dark.svg", "w").write(fn("dark"))
