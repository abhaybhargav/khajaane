#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
repository=${1:-}
python3 - "$repository" <<'PY' | pandoc --from=gfm --to=html5 --standalone --toc --toc-depth=2 --no-highlight --wrap=none --css=guide.css --metadata pagetitle="Vault credential broker guide" -o docs/index.html
import pathlib
import re
import sys

repo = sys.argv[1].rstrip("/")
source = pathlib.Path("README.md").read_text()
prefix = f"{repo}/blob/main/" if repo else "../"
source = re.sub(r"\]\(((?:examples|demo)/[^)]+)\)", lambda link: f"]({prefix}{link[1]})", source)
if repo:
    source = source.replace("# Vault credential broker for AI agents\n", f"# Vault credential broker for AI agents\n\n[Source repository]({repo})\n", 1)
    source = source.replace("From this directory, run:", f"Clone the repository and start the demo:\n\n```sh\ngit clone {repo}.git\ncd {repo.rsplit(chr(47), 1)[1]}\n```\n\nFrom this directory, run:", 1)
print(source)
PY
