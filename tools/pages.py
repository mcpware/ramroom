"""Generate static GitHub Pages from 20 lines per language in pages.txt."""
import json
from html import escape
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / "docs"
BASE = "https://mcpware.github.io/ramroom/"
GH = "https://github.com/mcpware/ramroom"
lines = Path(__file__).with_suffix(".txt").read_text().splitlines()
assert len(lines) % 20 == 0
pages = {}
for i in range(0, len(lines), 20):
    lang, name = lines[i].split("|")
    pages[lang] = (name, *lines[i + 1:i + 20])


def url(lang):
    return BASE if lang == "en" else BASE + lang.lower() + "/"


alternates = "".join(f'<link rel="alternate" hreflang="{k}" href="{url(k)}">\n' for k in pages)
alternates += f'<link rel="alternate" hreflang="x-default" href="{BASE}">'
languages = "".join(f'<a href="{url(k)}" lang="{k}" hreflang="{k}">{v[0]}</a>' for k, v in pages.items())
for lang, content in pages.items():
    (name, subject, heading, desc, actions, problem, why, how, q1, a1, q2, a2, steps, labels,
     query, captions, before, after, claude, codex) = map(escape, content)
    start, example, explain, setup, download, compare, tests = actions.split("|")
    faq, license_text, source = labels.split("|")
    local = "" if lang == "en" else "../"
    folder = OUT if lang == "en" else OUT / lang.lower()
    folder.mkdir(exist_ok=True)
    suffix = ".zh-HK" if lang == "zh-HK" else ""
    title = query + " · Ramroom"
    left, right = captions.split("|")
    readme = "README.md" if lang == "en" else f"README.{lang}.md"
    app = {"@context": "https://schema.org", "@type": "SoftwareApplication",
           "@id": BASE + "#ramroom", "name": "Ramroom", "url": BASE,
           "description": content[3], "image": BASE + "img/cover.jpg",
           "operatingSystem": ["Linux", "macOS", "Windows"],
           "applicationCategory": "DeveloperApplication",
           "license": GH + "/blob/main/LICENSE", "sameAs": GH,
           "downloadUrl": GH + "/releases/latest",
           "offers": {"@type": "Offer", "price": 0, "priceCurrency": "USD"}}
    html = f'''<!doctype html>
<html lang="{lang}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{title}</title>
<meta name="description" content="{desc}">
<meta name="robots" content="index,follow,max-image-preview:large">
<link rel="canonical" href="{url(lang)}">
{alternates}
<meta property="og:type" content="website">
<meta property="og:title" content="{title}">
<meta property="og:description" content="{desc}">
<meta property="og:url" content="{url(lang)}">
<meta property="og:image" content="{BASE}img/cover.jpg">
<meta name="twitter:card" content="summary_large_image">
<link rel="stylesheet" href="{local}site.css">
<script type="application/ld+json">{json.dumps(app, ensure_ascii=False)}</script>
</head>
<body>
<header><a class="brand" href="{url(lang)}"><span aria-hidden="true">R</span>Ramroom</a>
<nav><a href="#start">{setup}</a><a href="{GH}">GitHub ↗</a>
<details><summary>{name}</summary><div>{languages}</div></details></nav></header>
<main>
<section class="hero">
<div><p class="topic">{subject}</p>
<h1>{heading}</h1>
<p class="intro">{desc}</p>
<div class="buttons"><a class="primary" href="#start">{start} ↓</a><a href="#example">{example} ↓</a></div></div>
<img src="{local}img/cover.jpg" width="1200" height="670" alt="16 GB · 6 GB + 4 GB + 1 GB · 12 GB →">
</section>
<section class="row" id="how"><h2>{problem}</h2><div><p>{why}</p><p>{how}</p>
<a href="{GH}/blob/main/docs/how-it-works{suffix}.md">{explain} ↗</a></div></section>
<section id="example"><h2>{example}</h2>
<div class="comparison">
<figure><img loading="lazy" src="{local}img/without.jpg" width="640" height="640" alt=""><figcaption><strong>{left}</strong>{before}</figcaption></figure>
<figure><img loading="lazy" src="{local}img/with.jpg" width="640" height="640" alt=""><figcaption><strong>{right}</strong>{after}</figcaption></figure>
</div></section>
<section class="row" id="start"><h2>{setup}</h2><div>
<a href="{GH}/releases/latest">{download} · Linux / macOS / Windows ↗</a><p>{steps}</p>
<pre><code>ramroom setup
ramroom board
ramroom run -- python3 analysis.py</code></pre>
<p>Claude Code</p>
<pre><code>/plugin marketplace add mcpware/ramroom
/plugin install ramroom@mcpware</code></pre>
<p>{claude}</p><p><b>Codex</b> · {codex}</p>
<a href="{GH}#install">Claude Code · Codex ↗</a></div></section>
<section class="row" id="faq"><h2>{faq}</h2><div>
<h3>{q1}</h3><p>{a1}</p><a href="{GH}/blob/main/docs/queue-checks.md">{tests} ↗</a>
<h3>{q2}</h3><p>{a2}</p><a href="{GH}/blob/main/docs/similar-tools{suffix}.md">{compare} ↗</a></div></section>
</main>
<footer><a href="{GH}/blob/main/{readme}">README · {name}</a><a href="{local}llms.txt">llms.txt</a><a href="{local}benchmark/" lang="en">Benchmark ↗</a><a href="{GH}">{source} ↗</a><a href="{GH}/blob/main/LICENSE">{license_text}</a><span>MCPware · Ramroom</span></footer>
</body></html>
'''
    (folder / "index.html").write_text(html)

urls = "".join(f"  <url><loc>{url(k)}</loc></url>\n" for k in pages)
urls += f"  <url><loc>{BASE}benchmark/</loc></url>\n"
(OUT / "sitemap.xml").write_text('<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n' + urls + '</urlset>\n')
