"""Check the public HTML links, language map and sitemap without a browser."""
import json
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import urljoin
import xml.etree.ElementTree as ET

root = Path(__file__).resolve().parents[1] / 'docs'
base = 'https://mcpware.github.io/ramroom/'
assert (root / 'llms.txt').read_bytes() == (root.parent / 'llms.txt').read_bytes()
urls = {n.text for n in ET.parse(root / 'sitemap.xml').findall('.//{*}loc')}
pages = {base + str(p.relative_to(root)).removesuffix('index.html'): p for p in root.rglob('index.html')}
assert urls == pages.keys()


class Page(HTMLParser):
    def __init__(self):
        super().__init__()
        self.targets = []
        self.langs = {}
        self.ids = set()
        self.canonical = []
        self.heading = 0
        self.desc = ''
        self.jsonld = False
        self.app = None

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if 'id' in a:
            self.ids.add(a['id'])
        if tag == 'h1':
            self.heading += 1
        if a.get('name') == 'description':
            self.desc = a['content']
        if a.get('rel') == 'alternate':
            self.langs[a['hreflang']] = a['href']
        if a.get('rel') == 'canonical':
            self.canonical.append(a['href'])
        if tag == 'html':
            self.lang = a['lang']
        if tag == 'script' and a.get('type') == 'application/ld+json':
            self.jsonld = True
        self.targets.extend(a[k] for k in ['href', 'src'] if k in a)

    def handle_data(self, data):
        if self.jsonld:
            self.app = json.loads(data)
            self.jsonld = False


parsed = {}
for url, path in pages.items():
    doc = Page()
    doc.feed(path.read_text())
    assert doc.heading == 1 and doc.desc and doc.canonical == [url], url
    parsed[url] = doc
langs = {p.lang: u for u, p in parsed.items() if p.app}
assert len(langs) == 9
for url, doc in parsed.items():
    if doc.app:
        assert doc.langs == {**langs, 'x-default': base}
        assert doc.app['description'] == doc.desc and doc.app['name'] == 'Ramroom'
    for target in doc.targets:
        link, _, anchor = urljoin(url, target).partition('#')
        if link.startswith(base):
            assert link in pages or (root / link[len(base):]).is_file(), link
            if anchor:
                assert anchor in parsed[link].ids, target
print(len(pages), 'pages verified,', len(langs), 'languages')
