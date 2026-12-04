#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
repository=${1:-}
python3 - "$repository" <<'PY' | pandoc --from=gfm+raw_html --to=html5 --standalone --template=scripts/guide-template.html --section-divs --toc --toc-depth=2 --no-highlight --wrap=none --metadata pagetitle="Khajaane usage guide" --variable=repository:"${repository:-https://github.com/abhaybhargav/khajaane}" -o docs/index.html
import pathlib
import re
import sys

repo = sys.argv[1].rstrip("/")
source = pathlib.Path("README.md").read_text()
source = source.replace("# Khajaane\n\n", "", 1)
source = re.sub(r"^\[Read the published guide\][^\n]*\n\n", "", source, count=1, flags=re.M)
# Put the Compose demo and dashboard walkthrough before installation on the web.
intro, body = source.split("\n## ", 1)
sections = re.split(r"(?=^## )", "## " + body, flags=re.M)
quickstart = []
for heading in ("## Run the Compose demo", "## Use the operator dashboard"):
    section = next(section for section in sections if section.startswith(heading))
    sections.remove(section)
    quickstart.append(section)
source = "".join(quickstart + sections)
source = source.replace("## Understand the trust boundary\n", f"## Understand the trust boundary\n\n{intro.strip()}\n", 1)
lease = pathlib.Path("scripts/guide-lease.html").read_text().strip()
source = source.replace("## Dynamic PostgreSQL credentials\n", f"## Dynamic PostgreSQL credentials\n\n{lease}\n", 1)
prefix = f"{repo}/blob/main/" if repo else "../"
source = re.sub(r"\]\(((?:examples|demo)/[^)]+)\)", lambda link: f"]({prefix}{link[1]})", source)
if repo:
    source = source.replace("From this directory, run:", f"Clone the repository and start the demo:\n\n```sh\ngit clone {repo}.git\ncd {repo.rsplit(chr(47), 1)[1]}\n```\n\nFrom this directory, run:", 1)
print(source)
PY
