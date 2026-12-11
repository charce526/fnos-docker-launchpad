#!/usr/bin/env python3
"""Verify a DockLaunch .fpk package.

Usage: python scripts/verify-fpk.py [--fpk <path>]

Checks outer structure, manifest checksum/version/platform, pure-LF text,
tar exec bits, ELF architecture, PNG icon dimensions and the embedded
web UI markers (base guard, no root-absolute paths, [hidden] rule).
"""

import argparse
import hashlib
import io
import json
import re
import struct
import sys
import tarfile
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
APP_SRC = REPO / "fnos-app"
ELF_MACHINES = {"x86": 62, "arm": 183}

FAILURES = []


def check(name, ok, detail=""):
    status = "PASS" if ok else "FAIL"
    line = "[" + status + "] " + name
    if detail and not ok:
        line += " - " + detail
    print(line)
    if not ok:
        FAILURES.append(name)


def find_fpk(explicit):
    if explicit:
        return Path(explicit)
    matches = sorted(REPO.glob("fnos-docker-launchpad-*-x86.fpk"))
    if not matches:
        print("no fnos-docker-launchpad-*-x86.fpk found in repo root")
        sys.exit(2)
    return matches[-1]


def parse_manifest(text):
    fields = {}
    for line in text.splitlines():
        if "=" in line:
            key, _, value = line.partition("=")
            fields[key.strip()] = value.strip()
    return fields


def matches_elf_arch(data, platform):
    if len(data) < 20 or data[:4] != b"\x7fELF":
        return False, "not an ELF image"
    if data[4] != 2:
        return False, "not a 64-bit ELF"
    if data[5] != 1:
        return False, "not little-endian"
    e_machine = struct.unpack_from("<H", data, 18)[0]
    expected = ELF_MACHINES.get(platform)
    return e_machine == expected, f"e_machine={e_machine}, expected {expected}"


def png_size(data):
    if len(data) < 33 or data[:8] != b"\x89PNG\r\n\x1a\n":
        return None
    if data[12:16] != b"IHDR":
        return None
    w, h = struct.unpack_from(">II", data, 16)
    return w, h


def check_dom_guards():
    """Source-level guards: every getElementById used by the frontend JS must
    exist in index.html (anti white-screen guard), and no show-all /
    setShowAll / if(true) residue may remain anywhere in the frontend."""
    html = (REPO / "internal" / "webui" / "index.html").read_text(encoding="utf-8")
    html_ids = set(re.findall(r'id="([^"]+)"', html))
    js_dir = REPO / "internal" / "webui" / "assets"
    js_files = list(js_dir.rglob("*.js"))
    all_js = ""
    for path in js_files:
        all_js += path.read_text(encoding="utf-8") + "\n"
    used = set(re.findall(r'getElementById\(\s*"([^"]+)"\s*\)', all_js))
    missing = sorted(used - html_ids)
    check("every JS getElementById target exists in index.html",
          not missing, "missing: " + ", ".join(missing) if missing else "")
    residue = re.findall(r"show-all|showAll|setShowAll", all_js + html)
    check("no show-all / setShowAll residue in frontend", not residue,
          "found " + str(len(residue)) + " occurrence(s)")
    check("no if(true) residue in launchpad filter",
          "if (true)" not in (js_dir / "views" / "launchpad.js").read_text(encoding="utf-8"))
    lp = (js_dir / "views" / "launchpad.js").read_text(encoding="utf-8")
    check("launchpad has 4-state filter incl. hidden",
          '["hidden", "已隐藏"]' in lp)
    css = (js_dir / "style.css").read_text(encoding="utf-8")
    check("CSS has dark theme override via data-theme",
          ':root[data-theme="dark"]' in css)
    check("CSS has mobile 2-col grid", "repeat(2,minmax(0,1fr))" in css)
    check("index.html has no topbar theme-btn", 'id="theme-btn"' not in html)
    check("index.html has data-theme anti-FOUC script", "data-theme" in html)
    theme_src = (js_dir / "theme.js").read_text(encoding="utf-8")
    theme_exports = set(re.findall(r"export\s+(?:function|const|let|var)\s+([A-Za-z0-9_]+)", theme_src))
    theme_refs = set(re.findall(r'(?<!["\'/])\btheme\.([A-Za-z0-9_]+)', all_js)) - {"js"}
    missing_theme = sorted(theme_refs - theme_exports)
    check("every theme.<prop> call exists in theme.js exports",
          not missing_theme, "missing: " + ", ".join(missing_theme) if missing_theme else "")
    check("index.html has topbar custom-icon button", 'id="custom-btn"' in html)
    check("launchpad handles custom: synthetic services",
          "custom:" in (js_dir / "views" / "launchpad.js").read_text(encoding="utf-8"))
    check("custom views use the shared versioned preview URL",
          "api/icons/preview" in (js_dir / "api.js").read_text(encoding="utf-8") and
          all("customIconSrc(" in (js_dir / "views" / name).read_text(encoding="utf-8")
              for name in ("desktop.js", "launchpad.js")))
    check("httpapi registers preview route",
          "api/icons/preview" in (REPO / "internal" / "httpapi" / "httpapi.go").read_text(encoding="utf-8"))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--fpk", default=None)
    args = parser.parse_args()
    fpk_path = find_fpk(args.fpk)
    version = (APP_SRC / "VERSION").read_text(encoding="utf-8").strip()
    source_manifest = parse_manifest((APP_SRC / "manifest").read_text(encoding="utf-8"))
    print("verifying " + fpk_path.name + " (" + str(fpk_path.stat().st_size) + " bytes)\n")
    check_dom_guards()
    print()

    with tarfile.open(fpk_path, mode="r:gz") as outer:
        outer_members = outer.getmembers()
        members = {m.name: m for m in outer_members}
        expected_files = {"manifest", "app.tgz", "ICON.PNG", "ICON_256.PNG"}
        for directory in ("cmd", "config", "wizard"):
            expected_files.update(f"{directory}/{p.name}" for p in (APP_SRC / directory).iterdir() if p.is_file())
        check("outer archive contains only package files and directories",
              len(members) == len(outer_members) and set(members) == expected_files | {"cmd", "config", "wizard"})

        for name in ["manifest", "app.tgz", "ICON.PNG", "ICON_256.PNG"]:
            check("outer contains " + name, name in members)
        cmd_members = sorted(n for n in members if n.startswith("cmd/") and members[n].isfile())
        check("outer contains cmd/ scripts", len(cmd_members) >= 8, "got " + str(len(cmd_members)))
        check("outer contains config/", any(n.startswith("config/") for n in members))
        check("outer contains wizard/", any(n.startswith("wizard/") for n in members))

        if not {"manifest", "app.tgz"} <= members.keys():
            return 1
        manifest_raw = outer.extractfile("manifest").read()
        manifest = parse_manifest(manifest_raw.decode("utf-8"))
        app_tgz = outer.extractfile("app.tgz").read()
        real_md5 = hashlib.md5(app_tgz).hexdigest()
        check("manifest checksum matches app.tgz MD5", manifest.get("checksum") == real_md5,
              "manifest=" + str(manifest.get("checksum")) + " real=" + real_md5)
        for field, want in [("appname", "fnos-docker-launchpad"), ("display_name", "Docker 启动台"), ("source", "thirdparty"), ("install_type", "root"), ("desktop_uidir", "ui"), ("desktop_applaunchname", "fnos-docker-launchpad.main")]:
            check("manifest " + field, manifest.get(field) == want, "got " + str(manifest.get(field)))
        check("manifest desc present", bool(manifest.get("desc")))
        platform = manifest.get("platform")
        check("manifest and source versions match", manifest.get("version") == source_manifest.get("version") == version)
        check("manifest developer is charce526", manifest.get("developer") == "charce526")
        check("manifest platform matches the package filename",
              platform in ELF_MACHINES and fpk_path.name == f"fnos-docker-launchpad-{version}-{platform}.fpk")

        check("manifest has no CR", b"\r" not in manifest_raw)
        for name in sorted(expected_files - {"manifest", "app.tgz"}):
            member = members.get(name)
            source = (APP_SRC / name).read_bytes()
            if not name.endswith(".PNG"):
                source = source.replace(b"\r\n", b"\n")
            check(name + " matches the source file",
                  member is not None and member.isfile() and outer.extractfile(member).read() == source)

        for name in cmd_members:
            m = members.get(name)
            ok = m is not None and (m.mode & 0o111) != 0
            check(name + " carries exec bit", ok, "mode=" + (oct(m.mode) if m else "None"))

        with tarfile.open(fileobj=io.BytesIO(app_tgz), mode="r:gz") as inner:
            inner_members = inner.getmembers()
            imembers = {m.name: m for m in inner_members}
            expected_inner = {"fnos-docker-launchpad", "LICENSE", "OFL-NotoSansSC.txt"}
            expected_inner.update(p.relative_to(APP_SRC / "app").as_posix() for p in (APP_SRC / "app").rglob("*"))
            expected_inner.update(p.relative_to(APP_SRC).as_posix() for p in (APP_SRC / "config").rglob("*"))
            check("inner archive contains exactly the expected members",
                  len(imembers) == len(inner_members) and set(imembers) == expected_inner)
            bin_member = imembers.get("fnos-docker-launchpad")
            check("app.tgz contains the executable at root", bin_member is not None and bin_member.isfile())
            check("app.tgz has no nested app/ prefix (regression guard)", not any(n.startswith("app/") for n in imembers))
            for name in ["ui/config", "ui/images/icon_64.png", "ui/images/icon_256.png", "config/privilege", "config/resource"]:
                check("app.tgz contains " + name, name in imembers)
            bindata = b""
            if bin_member is not None and bin_member.isfile():
                check("app/fnos-docker-launchpad carries exec bit", (bin_member.mode & 0o111) != 0,
                      "mode=" + oct(bin_member.mode))
                bindata = inner.extractfile(bin_member).read()
                ok, detail = matches_elf_arch(bindata, platform)
                check("app/fnos-docker-launchpad ELF architecture matches manifest", ok, detail)
                webui_dir = REPO / "internal" / "webui"
                webui_files = [webui_dir / "index.html", *(p for p in (webui_dir / "assets").rglob("*") if p.is_file())]
                missing_assets = [p.relative_to(webui_dir).as_posix() for p in webui_files if p.read_bytes() not in bindata]
                check("embedded frontend matches current source files", not missing_assets, ", ".join(missing_assets))
                check("embedded Han glyph atlas matches the source",
                      (REPO / "internal/icons/fonts/han.bin.gz").read_bytes() in bindata)
                check("embedded UI contains <base> guard marker",
                      (b'createElement("base")' in bindata) or (b"createElement('base')" in bindata))
                check("embedded UI has no root-absolute /api/ reference", b'"/api/' not in bindata)
                check("embedded UI has no root-absolute /assets/ reference", b'"/assets/' not in bindata)
                check("embedded CSS carries [hidden] rule", b"[hidden]" in bindata)

            license_member = imembers.get("LICENSE")
            check("package includes the current MIT license",
                  license_member is not None and license_member.isfile() and
                  inner.extractfile(license_member).read() == (REPO / "LICENSE").read_bytes().replace(b"\r\n", b"\n"))
            font_license = imembers.get("OFL-NotoSansSC.txt")
            check("package includes the embedded font's license",
                  font_license is not None and font_license.isfile() and
                  inner.extractfile(font_license).read() ==
                  (REPO / "internal/icons/fonts/OFL-NotoSansSC.txt").read_bytes().replace(b"\r\n", b"\n"))
            check("embedded CSS has no direction rtl (BiDi URL bug regression)", b"direction: rtl" not in bindata)
            check("embedded frontend requests only valid icon sizes", b"icon?size=56" not in bindata and b"icon?size=32" not in bindata)
            entry = {}
            try:
                uicfg = json.load(inner.extractfile("ui/config"))
                entry = uicfg[".url"]["fnos-docker-launchpad.main"]
            except (KeyError, TypeError, ValueError):
                pass
            check("ui/config points to the application gateway and socket",
                  isinstance(entry, dict) and entry.get("gatewayPrefix") == "/app/fnos-docker-launchpad" and
                  entry.get("gatewaySocket") == "app.sock" and entry.get("url") == "/app/fnos-docker-launchpad/")
            check("embedded desktop page has re-add button", "重新加回桌面".encode("utf-8") in bindata)
            check("embedded HTML has data-theme anti-FOUC script", b"data-theme" in bindata)
            check("embedded HTML has no topbar theme-btn", b'id="theme-btn"' not in bindata)
            check("embedded CSS has dark theme override", b"data-theme" in bindata and b"dark" in bindata)
            check("embedded CSS has mobile 2-col grid", b"repeat(2" in bindata)
            check("embedded list mode uses .service-row class", b"service-row" in bindata)
            for name, expect in [("ui/images/icon_64.png", (64, 64)),
                                 ("ui/images/icon_256.png", (256, 256))]:
                m = imembers.get(name)
                if m is None:
                    check("icon " + name + " present", False)
                    continue
                size = png_size(inner.extractfile(m).read())
                check("icon " + name + " is PNG " + str(expect[0]) + "x" + str(expect[1]),
                      size == expect, "got " + str(size))

        for name, expect in [("ICON.PNG", (64, 64)), ("ICON_256.PNG", (256, 256))]:
            m = members.get(name)
            if m is None:
                check("icon " + name + " present", False)
                continue
            size = png_size(outer.extractfile(m).read())
            check("icon " + name + " is PNG " + str(expect[0]) + "x" + str(expect[1]),
                  size == expect, "got " + str(size))

    print()
    if FAILURES:
        print("FAILED: " + str(len(FAILURES)) + " check(s):")
        for f in FAILURES:
            print("  - " + f)
        return 1
    print("ALL CHECKS PASS")
    return 0


if __name__ == "__main__":
    sys.exit(main())
