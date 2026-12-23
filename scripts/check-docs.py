"""Check repository-relative Markdown links and committed PlantUML exports."""

from pathlib import Path
import re
import subprocess
from urllib.parse import unquote, urlsplit
from xml.etree import ElementTree

root = Path(__file__).resolve().parents[1]
paths = subprocess.check_output(
    ["git", "ls-files", "-z", "--", "*.md", "*.puml"], cwd=root
).decode().split("\0")
errors = []
for name in filter(None, paths):
    path = root / name
    if path.suffix == ".puml":
        svg = path.with_suffix(".svg")
        if not svg.is_file() or ElementTree.parse(svg).getroot().tag != "{http://www.w3.org/2000/svg}svg":
            errors.append(f"{name}: missing or invalid SVG")
        continue
    fenced = False
    for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if line.lstrip().startswith(("```", "~~~")):
            fenced = not fenced
        if fenced:
            continue
        for target in re.findall(r"\]\(([^\s)]+)\)", line):
            url = urlsplit(target)
            if url.scheme or url.netloc or not url.path:
                continue
            local = (path.parent / unquote(url.path)).resolve()
            if root not in local.parents or not local.exists():
                errors.append(f"{name}:{number}: invalid link {target}")
if errors:
    raise SystemExit("\n".join(errors))
print("Local Markdown links and PlantUML exports checked.")
