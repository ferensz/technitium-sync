#!/usr/bin/env python3
"""Build the nginx-ui plugin catalog (site/v1/index.json) from the GitHub releases.

Every published, non-draft release that carries the portable package and its
.sha256 file becomes a catalog release; the manifest snapshot and the signer
come from plugin.json and plugin.signer at the release tag. Needs the gh CLI
(GH_TOKEN in CI).

Format: https://nginxui.com/plugin/catalog
Usage:  scripts/catalog.py [--repo owner/name] [--out site]
"""

import argparse
import base64
import json
import re
import shutil
import subprocess
import sys
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

AUTHOR = "ferensz"
AUTHOR_PUBLIC_KEY = "RWQY1+yZB0FURi9mvFGhEQ6K1hvBs9tKw3wKewnUOpMkDnQ27mtQT+nB"
CATALOG_NAME = "Technitium DNS Sync (ferensz)"
CATEGORIES = ["dns", "integrations"]
LICENSE = "AGPL-3.0-only"
ICON = "webapp/public/icon.svg"

# Members of plugin.json the catalog's manifest snapshot may carry.
SNAPSHOT_KEYS = [
    "id", "name", "version", "description", "i18n", "homepage_url",
    "api_version", "min_nginx_ui_version", "server", "capabilities",
    "permissions", "requires", "requires_capabilities", "conflicts",
    "network_hosts", "permission_reasons", "screenshots",
]


def gh_api(path):
    out = subprocess.run(["gh", "api", path], check=True, capture_output=True, text=True).stdout
    return json.loads(out)


def gh_api_paginated(path):
    out = subprocess.run(["gh", "api", "--paginate", "--slurp", path],
                         check=True, capture_output=True, text=True).stdout
    return [item for page in json.loads(out) for item in page]


def file_at(repo, path, ref):
    data = gh_api(f"repos/{repo}/contents/{path}?ref={ref}")
    return base64.b64decode(data["content"]).decode()


def fetch_text(url):
    with urllib.request.urlopen(url, timeout=60) as r:
        return r.read().decode()


def signer_id(signer_text):
    m = re.search(r"minisign public key:?\s*([0-9A-Fa-f]{16})", signer_text)
    return m.group(1).upper() if m else None


def build_release(repo, rel):
    tag = rel["tag_name"]
    manifest = json.loads(file_at(repo, "plugin.json", tag))
    pkg_name = f"{manifest['id']}-{manifest['version']}.tar.gz"
    assets = {a["name"]: a for a in rel["assets"]}
    if pkg_name not in assets or pkg_name + ".sha256" not in assets:
        print(f"skip {tag}: no {pkg_name} with .sha256", file=sys.stderr)
        return None, manifest
    sha256 = fetch_text(assets[pkg_name + ".sha256"]["browser_download_url"]).split()[0]
    if not re.fullmatch(r"[0-9a-f]{64}", sha256):
        sys.exit(f"{tag}: malformed sha256 file")

    entry = {
        "version": manifest["version"],
        "released_at": rel["published_at"],
        "api_version": manifest["api_version"],
        "min_nginx_ui_version": manifest.get("min_nginx_ui_version"),
        "platforms": sorted(manifest.get("server", {}).get("executables", {})),
        "download_url": assets[pkg_name]["browser_download_url"],
        "sha256": sha256,
        "release_notes_url": rel["html_url"],
    }
    notes = (rel.get("body") or "").strip()
    if notes:
        entry["notes"] = notes[:4096]
    try:
        sid = signer_id(file_at(repo, "plugin.signer", tag))
        if sid:
            entry["signer"] = sid
    except subprocess.CalledProcessError:
        pass
    entry["manifest"] = {k: manifest[k] for k in SNAPSHOT_KEYS if k in manifest}
    return {k: v for k, v in entry.items() if v is not None}, manifest


def screenshots(repo, tag, manifest):
    """The catalog screenshots from the manifest's, read from the repository at tag."""
    base = f"https://raw.githubusercontent.com/{repo}/{tag}"
    captions = {lang: t.get("screenshot_captions", {}) for lang, t in manifest.get("i18n", {}).items()}
    out = []
    for shot in manifest.get("screenshots", []):
        entry = {"url": f"{base}/{shot['path']}"}
        if shot.get("dark_path"):
            entry["dark_url"] = f"{base}/{shot['dark_path']}"
        caption = {"en": shot["caption"]} if shot.get("caption") else {}
        caption.update({lang: c[shot["id"]] for lang, c in captions.items() if shot["id"] in c})
        if caption:
            entry["caption"] = caption
        out.append(entry)
    return out


def version_key(v):
    core, _, pre = v.partition("-")
    return tuple(int(x) for x in core.split(".")), pre == "", pre


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--repo", default="ferensz/technitium-sync")
    ap.add_argument("--out", default=str(ROOT / "site"))
    args = ap.parse_args()
    repo = args.repo
    out = Path(args.out)

    releases, latest_manifest, latest_tag = [], None, None
    for rel in gh_api_paginated(f"repos/{repo}/releases?per_page=100"):
        if rel["draft"]:
            continue
        entry, manifest = build_release(repo, rel)
        if entry:
            releases.append(entry)
            if latest_manifest is None or version_key(entry["version"]) > version_key(latest_manifest["version"]):
                latest_manifest, latest_tag = manifest, rel["tag_name"]
    if not releases:
        sys.exit("no releases with packages found")
    releases.sort(key=lambda r: version_key(r["version"]), reverse=True)

    m = latest_manifest
    raw = f"https://raw.githubusercontent.com/{repo}/main"
    pages = f"https://{repo.split('/')[0]}.github.io/{repo.split('/')[1]}"
    plugin = {
        "id": m["id"],
        "name": {"en": m["name"]},
        "description": {"en": m["description"]},
        "author": AUTHOR,
        "author_public_key": AUTHOR_PUBLIC_KEY,
        "homepage_url": m.get("homepage_url", f"https://github.com/{repo}"),
        "repository_url": f"https://github.com/{repo}",
        "readme_url": f"{raw}/README.md",
        "icon_url": f"{raw}/{ICON}",
        "categories": CATEGORIES,
        "capabilities": m.get("capabilities", []),
        "license": LICENSE,
        "trust": "community",
        "releases": releases,
    }
    shots = screenshots(repo, latest_tag, m)
    if shots:
        plugin["screenshots"] = shots
    catalog = {
        "schema_version": 1,
        "name": {"en": CATALOG_NAME},
        "icon": f"{pages}/icon.svg",
        "updated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "plugins": [plugin],
    }

    (out / "v1").mkdir(parents=True, exist_ok=True)
    (out / "v1" / "index.json").write_text(json.dumps(catalog, indent=2, ensure_ascii=False) + "\n")
    shutil.copy(ROOT / ICON, out / "icon.svg")
    print(f"{out / 'v1' / 'index.json'}: {len(releases)} release(s), newest {releases[0]['version']}")


if __name__ == "__main__":
    main()
