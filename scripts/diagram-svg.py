#!/usr/bin/env python3
"""Write docs/architecture.svg from the drawing inside docs/architecture.html.

The HTML page styles the drawing with CSS variables. A standalone SVG, as the
README shows it, needs those values written in, plus its own background.
"""
import pathlib
import re

root = pathlib.Path(__file__).resolve().parent.parent
html = (root / "docs" / "architecture.html").read_text()

variables = dict(re.findall(r"--([a-z0-9-]+):\s*(#[0-9a-fA-F]+)", html))
svg = re.search(r"<svg.*?</svg>", html, re.S).group(0)
rules = "\n".join(
    line.strip()
    for line in re.search(r"<style>(.*?)</style>", html, re.S).group(1).splitlines()
    if re.match(r"\s*(svg text|\.[a-z0-9-]+)\s*\{", line)
)
rules = re.sub(r"^svg text", "text", rules, flags=re.M)
rules = re.sub(r"var\(--([a-z0-9-]+)\)", lambda m: variables[m.group(1)], rules)

svg = svg.replace("<svg ", '<svg xmlns="http://www.w3.org/2000/svg" ', 1)
width, height = re.search(r'viewBox="0 0 (\d+) (\d+)"', svg).groups()
background = f'<rect width="{width}" height="{height}" rx="14" fill="{variables["panel"]}"/>'
svg = svg.replace("<defs>", f"<style>\n{rules}\n</style>\n    {background}\n    <defs>", 1)

(root / "docs" / "architecture.svg").write_text(svg + "\n")
print("wrote docs/architecture.svg")
