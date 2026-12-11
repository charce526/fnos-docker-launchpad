#!/usr/bin/env python3
"""Build the DockLaunch fnOS .fpk package.

Usage: python scripts/build-fpk.py [--arch x86|arm]

The fnOS package layout follows the official fpk spec:
  outer tar.gz (fnos-docker-launchpad-<ver>-<arch>.fpk)
    manifest            outer metadata incl. app.tgz checksum
    app.tgz             inner tar.gz: app/* + config/
    cmd/*               lifecycle scripts (0755, LF)
    config/privilege    run-as declaration
    config/resource     resource declaration
    wizard/*            install / uninstall guides
    ICON.PNG            64x64 package icon
    ICON_256.PNG        256x256 package icon

Every text member is written with pure LF endings and exact POSIX
modes via tarinfo, so NTFS permission quirks cannot leak into the
package.
"""

import argparse
import gzip
import hashlib
import io
import os
import subprocess
import sys
import tarfile
import tempfile
import shutil
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
APP_SRC = REPO / "fnos-app"

DIR_MODE = 0o755
FILE_MODE = 0o644
EXEC_MODE = 0o755
RN = b'\r\n'
LN = b'\n'
BINARY_EXTS = {'.png', '.ico', '.jpg', '.jpeg'}


def read_version() -> str:
    return (APP_SRC / "VERSION").read_text(encoding="utf-8").strip()


def go_arch(arch: str) -> str:
    return {"x86": "amd64", "arm": "arm64"}[arch]


def build_binary(out_path: Path, version: str, arch: str) -> None:
    env = dict(os.environ)
    env.update({
        "CGO_ENABLED": "0",
        "GOOS": "linux",
        "GOARCH": go_arch(arch),
    })
    cmd = [
        "go", "build", "-trimpath",
        "-ldflags", f"-s -w -X main.version={version}",
        "-o", str(out_path),
        "./cmd/server",
    ]
    print("+", " ".join(cmd))
    subprocess.run(cmd, cwd=REPO, env=env, check=True)


def add_bytes(tar: tarfile.TarFile, name: str, data: bytes, mode: int) -> None:
    info = tarfile.TarInfo(name=name)
    info.size = len(data)
    info.mode = mode
    info.mtime = 0
    info.uid = 0
    info.gid = 0
    info.uname = ""
    info.gname = ""
    tar.addfile(info, io.BytesIO(data))


def add_dir(tar: tarfile.TarFile, name: str) -> None:
    info = tarfile.TarInfo(name=name)
    info.type = tarfile.DIRTYPE
    info.mode = DIR_MODE
    info.mtime = 0
    info.uid = 0
    info.gid = 0
    info.uname = ""
    info.gname = ""
    tar.addfile(info)


def add_file_from(tar: tarfile.TarFile, src: Path, name: str, mode: int) -> None:
    data = src.read_bytes()
    if src.suffix.lower() not in BINARY_EXTS:
        data = data.replace(RN, LN)
    add_bytes(tar, name, data, mode)


def build_inner_tgz(build_dir: Path) -> bytes:
    """app.tgz contains app/* (with the fnos-docker-launchpad binary) and config/."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz", format=tarfile.GNU_FORMAT) as tar:
        # app/ tree
        app_dir = build_dir / "app"
        for path in sorted(app_dir.rglob("*")):
            rel = path.relative_to(app_dir).as_posix()
            if path == app_dir / "fnos-docker-launchpad":
                continue  # added explicitly below with the right mode
            if path.is_dir():
                add_dir(tar, rel)
            elif path.name == "index.cgi":
                add_file_from(tar, path, rel, EXEC_MODE)
            else:
                add_file_from(tar, path, rel, FILE_MODE)
        binary = app_dir / "fnos-docker-launchpad"
        if binary.exists():
            add_bytes(tar, "fnos-docker-launchpad", binary.read_bytes(), EXEC_MODE)
        # config/
        config_dir = build_dir / "config"
        for path in sorted(config_dir.rglob("*")):
            rel = path.relative_to(config_dir).as_posix()
            if path.is_dir():
                add_dir(tar, "config/" + rel)
            else:
                add_file_from(tar, path, "config/" + rel, FILE_MODE)
    return buf.getvalue()


def render_manifest(version: str, arch: str, checksum: str) -> bytes:
    """Build the outer manifest from fnos-app/manifest.

    All metadata (display_name, desc, install_type, ...) comes from the
    source manifest; only version / platform are rewritten for the
    target arch and the checksum line is appended.
    """
    lines = []
    for raw in (APP_SRC / "manifest").read_text(encoding="utf-8").splitlines():
        if not raw.strip():
            continue
        key, _, value = raw.partition("=")
        key = key.strip()
        value = value.strip()
        if key == "version":
            value = version
        elif key == "platform":
            value = arch
        elif key == "checksum":
            continue
        lines.append(f"{key} = {value}")
    lines.append(f"checksum              = {checksum}")
    return ("\n".join(lines) + "\n").encode("utf-8")


def main() -> int:
    parser = argparse.ArgumentParser(description="Build the DockLaunch .fpk")
    parser.add_argument("--arch", choices=["x86", "arm"], default="x86")
    args = parser.parse_args()

    version = read_version()
    out_path = REPO / f"fnos-docker-launchpad-{version}-{args.arch}.fpk"

    with tempfile.TemporaryDirectory(prefix="fnos-docker-launchpad-build-") as tmp:
        build_dir = Path(tmp)

        # 1) compile the linux binary
        binary = build_dir / "fnos-docker-launchpad"
        build_binary(binary, version, args.arch)

        # 2) assemble app/ from fnos-app/app + the binary
        app_dst = build_dir / "app"
        shutil.copytree(APP_SRC / "app", app_dst)
        shutil.copy2(REPO / "LICENSE", app_dst / "LICENSE")
        shutil.copy2(REPO / "internal/icons/fonts/OFL-NotoSansSC.txt", app_dst / "OFL-NotoSansSC.txt")
        shutil.copy2(binary, app_dst / "fnos-docker-launchpad")
        shutil.copytree(APP_SRC / "config", build_dir / "config")

        # 3) inner app.tgz
        inner = build_inner_tgz(build_dir)
        checksum = hashlib.md5(inner).hexdigest()

        # 4) outer manifest: the full fnos-app/manifest metadata with
        # version / platform rewritten and the checksum appended (LF only).
        manifest = render_manifest(version, args.arch, checksum)

        # 5) outer fpk (gzip tar)
        with tarfile.open(fileobj=out_path.open("wb"), mode="w:gz", format=tarfile.GNU_FORMAT) as tar:
            add_bytes(tar, "manifest", manifest, FILE_MODE)
            add_bytes(tar, "app.tgz", inner, FILE_MODE)
            add_dir(tar, "cmd")
            for script in sorted((APP_SRC / "cmd").iterdir()):
                add_file_from(tar, script, f"cmd/{script.name}", EXEC_MODE)
            add_dir(tar, "config")
            for cfg in sorted((APP_SRC / "config").iterdir()):
                add_file_from(tar, cfg, f"config/{cfg.name}", FILE_MODE)
            add_dir(tar, "wizard")
            for wiz in sorted((APP_SRC / "wizard").iterdir()):
                add_file_from(tar, wiz, f"wizard/{wiz.name}", FILE_MODE)
            add_file_from(tar, APP_SRC / "ICON.PNG", "ICON.PNG", FILE_MODE)
            add_file_from(tar, APP_SRC / "ICON_256.PNG", "ICON_256.PNG", FILE_MODE)

    size = out_path.stat().st_size
    print(f"built {out_path.name} ({size} bytes, checksum {checksum})")
    return 0


if __name__ == "__main__":
    sys.exit(main())
