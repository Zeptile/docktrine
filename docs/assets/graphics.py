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
# Every milestone, in order. Only a few get a card: see SHOWN below.
MILESTONES = [
 ("lb", "Load balancer", "Shipped", "TCP · UDP · HTTP, routed by rules",
  ["Routes mapped from your apps", "Replicas and failover", "WireGuard between nodes", "Replaces Nginx Proxy Manager"]),
 ("waf", "Firewall", "Shipped", "A WAF in the load balancer",
  ["OWASP rules on every route", "Patches for known CVEs", "Image scanning for CVEs", "Event log of what it blocked"]),
 ("net", "Private network", "Shipped", "Apps and people, by name",
  ["private: and uses: in the YAML", "Enforced on every node", "Dial in from your devices", "docktrine connect"]),
 ("sec", "Security", "Shipped", "Accounts, alerts and limits",
  ["Passkeys and one-time codes", "Approve what a key does", "Alerts by webhook and email", "Rate limits and bans"]),
 ("db", "Managed databases", "Shipped", "Like RDS, on your own nodes",
  ["PostgreSQL, linked to apps", "Restore to any second", "Snapshots on the node and S3", "Replicas and promotion"]),
 ("blob", "Blob storage", "Next", "Like S3, on your own nodes",
  ["An S3-compatible API", "Shards across nodes", "Survives a lost node", "Buckets linked to apps"]),
 ("cdn", "Static hosting", "Planned", "Like CloudFront, for your sites",
  ["Sites without a container", "Instant rollbacks", "Cached on your own nodes", "A hostname per preview"]),
 ("queue", "Compute queue", "Planned", "Jobs on any node with room",
  ["A container and a command", "Spare machines join in", "Retried when a node leaves", "Inputs and outputs in blobs"]),
]
# At most SHOWN cards: the latest shipped milestone and the ones after it.
# Earlier ones move to the "today" list, later ones to an "and more" at the end.
SHOWN = 4
SHIPPED = sum(m[2] == "Shipped" for m in MILESTONES)
FIRST = max(0, SHIPPED - 1)
CARDS = MILESTONES[FIRST:FIRST+SHOWN]
MORE = MILESTONES[FIRST+SHOWN:]
N = len(CARDS)
DONE = SHIPPED - FIRST  # cards before DONE have shipped
NEXT = min(DONE, N-1)  # the one in progress
X0, GAP = 40, 24
LW = 178  # the "today" point at the start of the timeline, before the cards
TODAY = ["Apps and stacks", "Zero-downtime deploys", "Backups and shells", "MCP for agents"] + [m[1] for m in MILESTONES[:FIRST]]
CW = 263
MW = 200
W, H = 2*X0 + LW + N*CW + (N-1)*GAP + (MW - CW/2 + 40 if MORE else 0), 600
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
    elif kind == "net":
        # a laptop and an app reach a service through a lock; a third app is refused
        sx = cx + 6
        o.append(f'<rect x="{px+16}" y="{cy-48}" width="46" height="26" rx="5" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        o.append(f'<path d="M{px+12} {cy-19}h54" stroke="{c["tileline"]}" stroke-width="3" stroke-linecap="round"/>')
        o.append(f'<path d="M{px+25} {cy-39}h20M{px+25} {cy-31}h12" stroke="{c["faint"]}" stroke-width="2.5" stroke-linecap="round"/>')
        for n, dy in enumerate((6, 34)):
            bad = n == 1
            o.append(f'<rect x="{px+18}" y="{cy+dy-11}" width="46" height="22" rx="6" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
            o.append(f'<circle cx="{px+29}" cy="{cy+dy}" r="3" fill="{c["gold"]}"/>')
            o.append(f'<path d="M{px+37} {cy+dy}h17" stroke="{c["faint"]}" stroke-width="2.5" stroke-linecap="round"/>')
            if bad:
                o.append(flow(f"M{px+68} {cy+dy}C{px+92} {cy+dy} {sx-48} {cy+20} {sx-34} {cy+20}", c, "1.4s"))
                bx, by = sx - 28, cy + 20
                o.append(f'<path d="M{bx-5} {by-5}l10 10M{bx+5} {by-5}l-10 10" stroke="{c["deep"]}" stroke-width="2.6" stroke-linecap="round"/>')
            else:
                o.append(flow(f"M{px+68} {cy+dy}C{px+92} {cy+dy} {sx-44} {cy} {sx-22} {cy}", c, "1.4s"))
        o.append(flow(f"M{px+68} {cy-34}C{px+92} {cy-34} {sx-44} {cy} {sx-22} {cy}", c, "1.4s"))
        o.append(f'<circle cx="{sx}" cy="{cy}" r="28" fill="{c["gold"]}" opacity=".16"><animate attributeName="r" values="22;30;22" dur="2.4s" repeatCount="indefinite"/></circle>')
        o.append(f'<path d="M{sx-9} {cy-6}v-7a9 9 0 0 1 18 0v7" fill="none" stroke="{c["gold"]}" stroke-width="4" stroke-linecap="round"/>')
        o.append(f'<rect x="{sx-16}" y="{cy-7}" width="32" height="26" rx="6" fill="{c["gold"]}"/>')
        o.append(f'<circle cx="{sx}" cy="{cy+5}" r="3.4" fill="{c["on"]}"/>')
        o.append(flow(f"M{sx+20} {cy}H{px+pw-76}", c, "1.2s"))
        o.append(cyl(px+pw-48, cy-16, 22, 7, 34, c, c["tile"], 1.8))
    elif kind == "sec":
        # someone signs in past a passkey; whatever looks wrong rings a bell
        kx = cx - 8
        ux = px + 18
        o.append(f'<rect x="{ux}" y="{cy-32}" width="56" height="64" rx="9" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        o.append(f'<circle cx="{ux+28}" cy="{cy-15}" r="7" fill="{c["gold"]}"/>')
        o.append(f'<path d="M{ux+15} {cy+5}a13 10 0 0 1 26 0z" fill="{c["gold"]}"/>')
        o.append(f'<rect x="{ux+9}" y="{cy+13}" width="38" height="10" rx="5" fill="{c["pill"]}"/>')
        for k in range(4):
            o.append(f'<circle cx="{ux+17+k*7.5}" cy="{cy+18}" r="1.9" fill="{c["deep"]}"/>')
        o.append(flow(f"M{ux+60} {cy}H{kx-28}", c, "1.4s"))
        o.append(f'<circle cx="{kx}" cy="{cy}" r="28" fill="{c["gold"]}" opacity=".16"><animate attributeName="r" values="22;30;22" dur="2.4s" repeatCount="indefinite"/></circle>')
        o.append(f'<circle cx="{kx}" cy="{cy}" r="21" fill="{c["gold"]}"/>')
        o.append(f'<circle cx="{kx-6}" cy="{cy}" r="5.5" fill="none" stroke="{c["on"]}" stroke-width="2.6"/>')
        o.append(f'<path d="M{kx} {cy}h12v5M{kx+7} {cy}v4" fill="none" stroke="{c["on"]}" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"/>')
        bx = px + pw - 46
        o.append(flow(f"M{kx+26} {cy}H{bx-28}", c, "1.4s"))
        o.append(f'<rect x="{bx-24}" y="{cy-26}" width="50" height="52" rx="10" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        o.append(f'<path d="M{bx-12} {cy+8}c4-4 3-9 3-13a10 10 0 0 1 20 0c0 4-1 9 3 13z" fill="{c["gold"]}"/>')
        o.append(f'<path d="M{bx-3} {cy+13}a4.5 4.5 0 0 0 8 0" fill="none" stroke="{c["gold"]}" stroke-width="2.4" stroke-linecap="round"/>')
        o.append(f'<circle cx="{bx+22}" cy="{cy-24}" r="7" fill="{c["deep"]}"><animate attributeName="opacity" values="1;.35;1" dur="2s" repeatCount="indefinite"/></circle>')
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
    elif kind == "waf":
        # requests reach a shield; bad ones stop there, good ones pass, each one logged
        sx = cx - 6
        for n, dy in enumerate((-28, 0, 28)):
            bad = n == 1
            end = sx - 30 if bad else sx - 4
            o.append(flow(f"M{px+24} {cy+dy}C{px+56} {cy+dy} {sx-44} {cy+dy*.4} {end} {cy+dy*.4}", c, "1.4s"))
            o.append(f'<circle cx="{px+20}" cy="{cy+dy}" r="4" fill="{c["faint"]}"/>')
            if bad:
                bx, by = sx - 26, cy
                o.append(f'<path d="M{bx-5} {by-5}l10 10M{bx+5} {by-5}l-10 10" stroke="{c["deep"]}" stroke-width="2.6" stroke-linecap="round"/>')
        o.append(f'<circle cx="{sx}" cy="{cy}" r="30" fill="{c["gold"]}" opacity=".16"><animate attributeName="r" values="24;32;24" dur="2.4s" repeatCount="indefinite"/></circle>')
        o.append(f'<path d="M{sx} {cy-26}l20 7v13c0 13-9 21-20 26c-11-5-20-13-20-26v-13z" fill="{c["gold"]}"/>')
        o.append(f'<path d="M{sx-8} {cy}l5.5 5.5l10.5-11" fill="none" stroke="{c["on"]}" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"/>')
        o.append(flow(f"M{sx+24} {cy}H{px+pw-82}", c, "1.2s"))
        # the event log
        lx, lw = px+pw-76, 58
        o.append(f'<rect x="{lx}" y="{cy-36}" width="{lw}" height="72" rx="8" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        for k in range(4):
            ly = cy - 24 + k*16
            o.append(f'<circle cx="{lx+10}" cy="{ly}" r="3" fill="{c["deep"] if k == 1 else c["gold"]}"/>')
            o.append(f'<path d="M{lx+18} {ly}h{28 - (k%2)*9}" stroke="{c["faint"]}" stroke-width="2.4" stroke-linecap="round"/>')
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

def describe():
    parts = ["Shipped today: " + ", ".join(TODAY) + "."]
    for i, (_, title, status, tag, bullets) in enumerate(CARDS, FIRST+1):
        parts.append(f"Milestone {i}, {status.lower()}: {title}. {tag}. {', '.join(bullets)}.")
    if MORE:
        parts.append("And more after that: " + ", ".join(m[1] for m in MORE) + ".")
    return " ".join(parts)

def svg(theme):
    c = T[theme]
    o = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" role="img" aria-labelledby="t d" font-family="system-ui, -apple-system, \'Segoe UI\', Roboto, sans-serif">',
     '<title id="t">Docktrine roadmap</title>',
     f'<desc id="d">{describe()}</desc>',
     '<defs>',
     f'<linearGradient id="bg" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="{c["bg1"]}"/><stop offset="1" stop-color="{c["bg2"]}"/></linearGradient>',
     f'<linearGradient id="card" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{c["card1"]}"/><stop offset="1" stop-color="{c["card2"]}"/></linearGradient>',
     f'<linearGradient id="panel" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{c["panel1"]}"/><stop offset="1" stop-color="{c["panel2"]}"/></linearGradient>',
     f'<linearGradient id="hi" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="{c["light"]}"/><stop offset=".5" stop-color="{c["gold"]}"/><stop offset="1" stop-color="{c["deep"]}"/></linearGradient>',
     f'<linearGradient id="track" gradientUnits="userSpaceOnUse" x1="{X0+10}" y1="0" x2="{X0+LW+CW/2+NEXT*(CW+GAP)}" y2="0"><stop offset="0" stop-color="{c["deep"]}"/><stop offset="1" stop-color="{c["light"]}"/></linearGradient>',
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
    items = [("Next", "next"), ("Shipped", "done")]
    if any(card[2] == "Planned" for card in CARDS): items.insert(0, ("Planned", "hollow"))
    for label, kind in items:
        tw = 7.6*len(label)
        o.append(f'<text x="{lx}" y="70" font-size="13" font-weight="600" fill="{c["sub"]}" text-anchor="end">{label}</text>')
        dx = lx - tw - 12
        if kind == "done": o.append(f'<circle cx="{dx}" cy="65.5" r="5.5" fill="{c["gold"]}"/>')
        elif kind == "next": o.append(f'<circle cx="{dx}" cy="65.5" r="5.5" fill="{c["bg1"]}" stroke="{c["gold"]}" stroke-width="3"/>')
        else: o.append(f'<circle cx="{dx}" cy="65.5" r="5" fill="none" stroke="{c["faint"]}" stroke-width="2"/>')
        lx = dx - 22
    # timeline
    xs = [X0 + LW + i*(CW+GAP) + CW/2 for i in range(N)]
    xt = X0 + 10
    o.append(f'<path d="M{xt} {TL}H{xs[-1]}" stroke="{c["line"]}" stroke-width="3" stroke-dasharray="1 9" stroke-linecap="round"/>')
    o.append(f'<path d="M{xt} {TL}H{xs[NEXT]}" stroke="url(#track)" stroke-width="4" stroke-linecap="round"/>')
    labels = [f"MILESTONE {FIRST+i+1}" for i in range(N)]
    # today: a checked point with what already works, in place of a card
    o.append(f'<text x="{X0}" y="{TL-22}" font-size="12" font-weight="700" letter-spacing="2" fill="{c["gold"]}">TODAY</text>')
    o.append(f'<path d="M{xt} {TL+10}V{CY+16+27*(len(TODAY)-1)}" stroke="{c["gold"]}" stroke-width="1.5" opacity=".45"/>')
    o.append(check(xt, TL, 10, c))
    for j, t in enumerate(TODAY):
        o.append(f'<text x="{xt+16}" y="{CY+20+j*27}" font-size="13" fill="{c["sub"]}">{t}</text>')
    for i, x in enumerate(xs):
        col = c["gold"] if i <= NEXT else c["faint"]
        o.append(f'<text x="{x}" y="{TL-22}" font-size="12" font-weight="700" letter-spacing="2" fill="{col}" text-anchor="middle">{labels[i]}</text>')
        o.append(f'<path d="M{x} {TL+10}V{CY}" stroke="{col}" stroke-width="1.5" opacity=".45"/>')
        if i < DONE:
            o.append(check(x, TL, 10, c))
        elif i == NEXT:
            o.append(f'<circle cx="{x}" cy="{TL}" r="10" fill="none" stroke="{c["gold"]}" stroke-width="2" opacity=".6"><animate attributeName="r" values="10;20" dur="2s" repeatCount="indefinite"/><animate attributeName="opacity" values=".6;0" dur="2s" repeatCount="indefinite"/></circle>')
            o.append(f'<circle cx="{x}" cy="{TL}" r="9" fill="{c["bg1"]}" stroke="{c["gold"]}" stroke-width="4"/>')
            o.append(f'<circle cx="{x}" cy="{TL}" r="3.5" fill="{c["gold"]}"/>')
        else:
            o.append(f'<circle cx="{x}" cy="{TL}" r="8" fill="{c["bg1"]}" stroke="{c["faint"]}" stroke-width="2.5"/>')
    # cards
    for i, (kind, title, status, tag, bullets) in enumerate(CARDS):
        x = X0 + LW + i*(CW+GAP)
        if i == NEXT:
            o.append(f'<rect x="{x+10}" y="{CY+20}" width="{CW-20}" height="{CH-20}" rx="20" fill="{c["gold"]}" opacity=".35" filter="url(#glowf)"/>')
        o.append(f'<rect x="{x}" y="{CY}" width="{CW}" height="{CH}" rx="20" fill="url(#card)" stroke="{"url(#hi)" if i==NEXT else c["cardline"]}" stroke-width="{2 if i==NEXT else 1.2}" filter="url(#sh)"/>')
        px, py, pw, ph = x+14, CY+14, CW-28, 136
        o.append(f'<rect x="{px}" y="{py}" width="{pw}" height="{ph}" rx="13" fill="url(#panel)"/>')
        o.append(f'<rect x="{px}" y="{py}" width="{pw}" height="{ph}" rx="13" fill="url(#dots)" opacity=".8"/>')
        o.append(illo(kind, px, py, pw, ph, c))
        # pill
        pwid = 7.6*len(status) + 30
        pfill = c["gold"] if i <= NEXT else c["pill"]
        ptext = c["on"] if i <= NEXT else c["deep"]
        o.append(f'<rect x="{px+10}" y="{py+10}" width="{pwid}" height="24" rx="12" fill="{pfill}"/>')
        o.append(f'<circle cx="{px+22}" cy="{py+22}" r="3.2" fill="{ptext}"/>')
        o.append(f'<text x="{px+31}" y="{py+26.5}" font-size="12" font-weight="700" fill="{ptext}">{status}</text>')
        o.append(f'<text x="{px+pw-12}" y="{py+28}" font-size="15" font-weight="800" fill="{c["faint"]}" text-anchor="end" opacity=".7">{FIRST+i+1:02d}</text>')
        tx = x + 22
        o.append(f'<text x="{tx}" y="{CY+182}" font-size="19" font-weight="750" fill="{c["title"]}" letter-spacing="-.2">{title}</text>')
        o.append(f'<text x="{tx}" y="{CY+205}" font-size="13.5" font-weight="600" fill="{c["gold"]}">{tag}</text>')
        o.append(f'<path d="M{tx} {CY+222}H{x+CW-22}" stroke="{c["cardline"]}" stroke-width="1.2"/>')
        for j, b in enumerate(bullets):
            by = CY + 250 + j*27
            if i < DONE:
                o.append(check(tx+6, by-4.5, 6, c))
            else:
                o.append(f'<rect x="{tx+2.5}" y="{by-8}" width="7" height="7" rx="1.5" fill="none" stroke="{c["gold"]}" stroke-width="1.8" transform="rotate(45 {tx+6} {by-4.5})"/>')
            o.append(f'<text x="{tx+20}" y="{by}" font-size="14" fill="{c["sub"]}">{b}</text>')
    # and more: the timeline trails off past the last card
    if MORE:
        tx = xs[-1] + 16
        o.append(f'<defs><linearGradient id="fade" gradientUnits="userSpaceOnUse" x1="{tx}" y1="0" x2="{tx+MW-60}" y2="0"><stop offset="0" stop-color="{c["line"]}"/><stop offset="1" stop-color="{c["line"]}" stop-opacity="0"/></linearGradient></defs>')
        o.append(f'<path d="M{tx} {TL}H{tx+MW-60}" stroke="url(#fade)" stroke-width="3" stroke-dasharray="1 9" stroke-linecap="round"/>')
        o.append(f'<text x="{tx+MW-50}" y="{TL+4.5}" font-size="13" font-style="italic" fill="{c["faint"]}">and more</text>')
    o.append("</svg>")
    return "\n".join(o) + "\n"

# ---------------------------------------------------------------- architecture
AW, AH = 1240, 640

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

def card(c, x, y, w, h, hi=False):
    o = []
    if hi:
        o.append(f'<rect x="{x+10}" y="{y+20}" width="{w-20}" height="{h-20}" rx="20" fill="{c["gold"]}" opacity=".3" filter="url(#glowf)"/>')
    o.append(f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="20" fill="url(#card)" stroke="{"url(#hi)" if hi else c["cardline"]}" stroke-width="{2 if hi else 1.2}" filter="url(#sh)"/>')
    return o

def panel(c, x, y, w, h):
    return [f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="13" fill="url(#panel)"/>',
            f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="13" fill="url(#dots)" opacity=".8"/>']

def text(x, y, s, size, fill, weight=400, anchor="start", extra=""):
    return f'<text x="{x}" y="{y}" font-size="{size}" font-weight="{weight}" fill="{fill}" text-anchor="{anchor}" {extra}>{s}</text>'

# The two ways through run left to right, each on its own row, and meet only
# on the far side of the tunnel: no line crosses another or runs under a label
RA, RM, RB = 252, 370, 488

def person_card(c, y, kind, title, tag):
    x, w, h = 40, 250, 206
    top = y - h/2
    o = card(c, x, top, w, h)
    px, py, pw, ph = x+14, top+14, w-28, 112
    o += panel(c, px, py, pw, ph)
    cx, cy = px+pw/2, py+ph/2
    if kind == "ship":
        # a laptop with a deploy in its terminal
        o.append(f'<rect x="{cx-58}" y="{cy-40}" width="116" height="70" rx="8" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        o.append(f'<path d="M{cx-74} {cy+36}h148" stroke="{c["gold"]}" stroke-width="6" stroke-linecap="round"/>')
        o.append(f'<path d="M{cx-44} {cy-25}l6 5l-6 5" fill="none" stroke="{c["gold"]}" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"/>')
        o.append(f'<path d="M{cx-30} {cy-20}h44" stroke="{c["gold"]}" stroke-width="3" stroke-linecap="round"/>')
        o.append(f'<path d="M{cx-44} {cy-5}h58M{cx-44} {cy+8}h36" stroke="{c["faint"]}" stroke-width="2.6" stroke-linecap="round"/>')
        o.append(check(cx+38, cy+8, 9, c))
    else:
        # a browser window, and a phone in front of it
        o.append(f'<rect x="{cx-66}" y="{cy-38}" width="112" height="76" rx="8" fill="{c["tile"]}" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        for k in range(3):
            o.append(f'<circle cx="{cx-56+k*8}" cy="{cy-28}" r="2.2" fill="{c["faint"]}"/>')
        o.append(f'<rect x="{cx-30}" y="{cy-32}" width="66" height="8" rx="4" fill="{c["pill"]}"/>')
        o.append(f'<path d="M{cx-66} {cy-18}h112" stroke="{c["tileline"]}" stroke-width="1.5"/>')
        o.append(f'<rect x="{cx-54}" y="{cy-8}" width="34" height="34" rx="5" fill="{c["gold"]}"/>')
        o.append(f'<path d="M{cx-10} {cy-3}h40M{cx-10} {cy+8}h40M{cx-10} {cy+19}h22" stroke="{c["faint"]}" stroke-width="2.6" stroke-linecap="round"/>')
        o.append(f'<rect x="{cx+36}" y="{cy-16}" width="34" height="58" rx="7" fill="{c["card1"]}" stroke="{c["gold"]}" stroke-width="2"/>')
        o.append(f'<rect x="{cx+43}" y="{cy-6}" width="20" height="16" rx="3" fill="{c["light"]}"/>')
        o.append(f'<path d="M{cx+43} {cy+19}h20M{cx+43} {cy+27}h12" stroke="{c["faint"]}" stroke-width="2.4" stroke-linecap="round"/>')
    o.append(text(x+22, top+158, title, 19, c["title"], 750, extra='letter-spacing="-.2"'))
    o.append(text(x+22, top+181, tag, 13.5, c["gold"], 600))
    return o

def emblem(c, kind, x, y):
    """A gold sign in the roadmap's style, 40px."""
    g, on = c["gold"], c["on"]
    if kind == "lb":
        return (f'<rect x="{x-14}" y="{y-14}" width="28" height="28" rx="8" fill="{g}" transform="rotate(45 {x} {y})"/>'
                f'<path d="M{x-7} {y}h14M{x+2.5} {y-4.5}l4.5 4.5l-4.5 4.5" fill="none" stroke="{on}" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round"/>')
    if kind == "waf":
        return (f'<path d="M{x} {y-20}l16 5.5v10c0 10.5-7 17-16 21c-9-4-16-10.500-16-21v-10z" fill="{g}"/>'
                f'<path d="M{x-6.500} {y-.5}l4.500 4.500l8.500-9" fill="none" stroke="{on}" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/>')
    if kind == "lock":
        return (f'<circle cx="{x}" cy="{y}" r="32" fill="{g}" opacity=".16"><animate attributeName="r" values="27;35;27" dur="2.4s" repeatCount="indefinite"/></circle>'
                f'<path d="M{x-9} {y-6}v-7a9 9 0 0 1 18 0v7" fill="none" stroke="{g}" stroke-width="4" stroke-linecap="round"/>'
                f'<rect x="{x-16}" y="{y-7}" width="32" height="26" rx="6" fill="{g}"/><circle cx="{x}" cy="{y+5}" r="3.4" fill="{on}"/>')
    if kind == "hub":
        o = [f'<path d="M{x-13} {y+10}L{x} {y-3}L{x+13} {y+10}M{x} {y-3}V{y-15}" fill="none" stroke="{g}" stroke-width="2.6"/>']
        o += [f'<circle cx="{x+dx}" cy="{y+dy}" r="{r}" fill="{g}"/>' for dx, dy, r in ((0, -2, 7.5), (-14, 11, 5), (14, 11, 5), (0, -16, 5))]
        return "".join(o)
    return f'<g transform="translate({x-19} {y-19}) scale(1.1875)">{LOGO.format(g=g)}</g>'

def node(c, x, y, w, name, tag, apps):
    h = 100
    top = y - h/2
    o = card(c, x, top, w, h)
    # the rack
    for k in (0, 1):
        ry = y - 19 + k*20
        o.append(f'<rect x="{x+18}" y="{ry}" width="36" height="17" rx="5" fill="{c["pill"]}" stroke="{c["tileline"]}" stroke-width="1.2"/>')
        o.append(f'<circle cx="{x+27}" cy="{ry+8.5}" r="2.4" fill="{c["gold"]}"/><path d="M{x+34} {ry+8.5}h12" stroke="{c["faint"]}" stroke-width="2.4" stroke-linecap="round"/>')
    o.append(text(x+68, y-4, name, 17, c["title"], 750))
    o.append(text(x+68, y+16, tag, 13, c["sub"]))
    # its containers
    bw, right = 66, x + w - 18
    for k, a in enumerate(apps):
        bx = right - (len(apps)-k)*(bw+10) + 10
        o.append(f'<rect x="{bx}" y="{y-25}" width="{bw}" height="50" rx="10" fill="url(#panel)" stroke="{c["tileline"]}" stroke-width="1.2"/>')
        o.append(text(bx+bw/2, y+5, a, 14, c["title"], 650, "middle"))
        o.append(check(bx+bw-3, y-24, 7.5, c))
    return o

def architecture(theme):
    c = T[theme]
    o = [f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {AW} {AH}" role="img" aria-labelledby="t d" font-family="system-ui, -apple-system, \'Segoe UI\', Roboto, sans-serif">',
         '<title id="t">How Docktrine works</title>',
         '<desc id="d">Two paths run from left to right through one gateway. You, your CI or an assistant deploy to Docktrine on the gateway over HTTPS: its web UI, API, MCP server and image registry. Docktrine deploys to the nodes over SSH. Visitors reach the firewall and the load balancer on the same gateway, which send their requests to the replicas of each app. Both paths go through an encrypted WireGuard tunnel that the nodes open themselves, so a node can be a VPS, a machine at home behind NAT or a spare one in the office, with no agent and no open ports.</desc>']
    o += defs(c, AW, AH)
    o += header(c, "How Docktrine", "works", "One gateway takes your deploys and your visitors. Nodes dial in to it from anywhere: no node agents, no open ports.")
    GX, GW, NX, NW = 384, 316, 884, 316
    BX, BW, BUS = 724, 114, 861
    # lines first, so boxes cover their ends
    lines = []
    for y in (RA, RB):
        lines.append(flow(f"M294 {y}H{GX-6}", c, "1.4s", 2.5))
    o += lines
    # the tunnel
    o.append(f'<rect x="{BX}" y="{RA-56}" width="{BW}" height="{RB-RA+112}" rx="24" fill="{c["pill"]}" opacity=".5"/>')
    o.append(f'<rect x="{BX}" y="{RA-56}" width="{BW}" height="{RB-RA+112}" rx="24" fill="none" stroke="{c["gold"]}" stroke-width="1.5" stroke-dasharray="5 6" opacity=".6"/>')
    # through it, then up or down to each node: the ends to the outer nodes,
    # both to the middle one
    o.append(flow(f"M{GX+GW+4} {RA}H{NX-6}", c, "1.4s", 2.5))
    o.append(flow(f"M{GX+GW+4} {RB}H{NX-6}", c, "1.4s", 2.5))
    o.append(flow(f"M{BUS-14} {RA}Q{BUS} {RA} {BUS} {RA+14}V{RM-14}Q{BUS} {RM} {BUS+14} {RM}H{NX-6}", c, "1.4s", 2.5))
    o.append(flow(f"M{BUS-14} {RB}Q{BUS} {RB} {BUS} {RB-14}V{RM+14}Q{BUS} {RM} {BUS+14} {RM}", c, "1.4s", 2.5))
    # arrowheads where a path arrives
    for x, y in ((GX-4, RA), (GX-4, RB), (NX-4, RA), (NX-4, RM), (NX-4, RB)):
        o.append(f'<path d="M{x-7} {y-6}l7 6l-7 6" fill="none" stroke="{c["gold"]}" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"/>')
    cap = 'letter-spacing=".3"'
    o.append(text(337, RA-14, "deploys", 12.5, c["deep"], 700, "middle", cap))
    o.append(text(337, RB-14, "requests", 12.5, c["deep"], 700, "middle", cap))
    mx = BX + BW/2
    o.append(text(mx, RA-16, "SSH", 12.5, c["deep"], 700, "middle", cap))
    o.append(text(mx, RB+27, "traffic", 12.5, c["deep"], 700, "middle", cap))
    o.append(emblem(c, "lock", mx, RM-12))
    o.append(text(mx, RM+42, "WireGuard", 14.5, c["title"], 750, "middle"))
    o.append(text(mx, RM+60, "encrypted", 12, c["sub"], 400, "middle"))
    # who uses it
    o += person_card(c, RA, "ship", "You, CI or an agent", "CLI · web UI · MCP")
    o += person_card(c, RB, "visit", "Visitors", "HTTPS · TCP · UDP")
    # the gateway
    top, bottom = 126, 604
    o += card(c, GX, top, GW, bottom-top, hi=True)
    o.append(text(GX+24, top+37, "Gateway", 21, c["title"], 750, extra='letter-spacing="-.2"'))
    o.append(text(GX+GW-24, top+36, "one public address", 13.5, c["gold"], 600, "end"))
    rows = [(RA, "logo", "Docktrine", "UI, API and image registry,", "deploys with no downtime"),
            (RM, "hub", "WireGuard hub", "Nodes and your devices", "dial out to it"),
            (RB, "waf", "Firewall", "OWASP rules", "CVE patches")]
    for y, kind, title, s1, s2 in rows:
        o += panel(c, GX+16, y-48, GW-32, 96)
        if kind == "waf":
            half = (GW-32)/2
            for k, (kd, t, a, b) in enumerate((("waf", "Firewall", "OWASP rules", ""), ("lb", "Load balancer", "TLS, failover", ""))):
                ex = GX+16 + half*k + half/2
                o.append(emblem(c, kd, ex, y-17))
                o.append(text(ex, y+22, t, 14.5, c["title"], 750, "middle"))
                o.append(text(ex, y+39, a, 12.5, c["sub"], 400, "middle"))
            o.append(flow(f"M{GX+16+half/2+26} {y-17}H{GX+16+half*1.5-28}", c, "1.2s", 2.2))
        else:
            o.append(emblem(c, kind, GX+56, y))
            o.append(text(GX+96, y-15, title, 16, c["title"], 750))
            o.append(text(GX+96, y+6, s1, 13, c["sub"]))
            o.append(text(GX+96, y+24, s2, 13, c["sub"]))
    o.append(text(GX+GW/2, bottom-27, "The only machine that needs open ports", 13, c["sub"], 400, "middle"))
    # the nodes
    for y, name, tag, apps in ((RA, "Node 1", "a VPS", ["shop", "api"]), (RM, "Node 2", "at home", ["shop", "db"]), (RB, "Node 3", "a spare PC", ["shop", "wiki"])):
        o += node(c, NX, y, NW, name, tag, apps)
    o.append(text(NX+NW/2, RB+82, "Replicas take over when a node goes away", 12, c["sub"], 400, "middle"))
    o.append("</svg>")
    return "\n".join(o) + "\n"

if __name__ == "__main__":
    out = sys.argv[1] if len(sys.argv) > 1 else "."
    for name, fn in (("roadmap", svg), ("architecture", architecture)):
        open(f"{out}/{name}.svg", "w").write(fn("light"))
        open(f"{out}/{name}-dark.svg", "w").write(fn("dark"))
