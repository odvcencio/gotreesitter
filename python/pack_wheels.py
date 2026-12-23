#!/usr/bin/env python3
"""Build platform-tagged pure-binary Python wheels (py3-none-<platform>) for gotreesitter.

Uses only the Python standard library + Go toolchain (`CGO_ENABLED=0`).
Each wheel bundles a static gotreesitter CLI binary built with
`-tags=gotreesitter_no_copyleft`, so one Linux host can cross-build all 8
platform wheels (Linux glibc/musl x64+arm64, macOS arm64+x64, Windows x64+arm64).

Usage:
    python3 python/pack_wheels.py 1.0.0rc4 python/dist/1.0.0rc4 --local
    python3 python/pack_wheels.py 1.0.0rc4 python/dist/1.0.0rc4 --local --targets manylinux_x64
"""

from __future__ import annotations

import argparse
import base64
import hashlib
import os
import re
import subprocess
import tempfile
import zipfile
from pathlib import Path
from typing import Dict, List, Tuple

TARGETS: List[Tuple[str, str, str, str, Dict[str, str]]] = [
    # (id, wheel_platform_tag, goos, goarch, extra_env)
    # The macOS tags name the oldest macOS that a program built with Go 1.26
    # runs on. Raise them together with the Go version of package-artifacts.yml.
    ("manylinux_x64", "manylinux2014_x86_64", "linux", "amd64", {"GOAMD64": "v1"}),
    ("musllinux_x64", "musllinux_1_1_x86_64", "linux", "amd64", {"GOAMD64": "v1"}),
    ("manylinux_arm64", "manylinux2014_aarch64", "linux", "arm64", {}),
    ("musllinux_arm64", "musllinux_1_1_aarch64", "linux", "arm64", {}),
    ("darwin_arm64", "macosx_12_0_arm64", "darwin", "arm64", {}),
    ("darwin_x64", "macosx_12_0_x86_64", "darwin", "amd64", {"GOAMD64": "v1"}),
    ("win_x64", "win_amd64", "windows", "amd64", {"GOAMD64": "v1"}),
    ("win_arm64", "win_arm64", "windows", "arm64", {}),
]


def pep440_version(version: str) -> str:
    """Convert SemVer prereleases like 1.0.0-rc.3 to PEP 440 1.0.0rc3."""
    m = re.fullmatch(r"(\d+\.\d+\.\d+)-rc\.(\d+)", version)
    if m:
        return f"{m.group(1)}rc{m.group(2)}"
    return version


def release_tag(version: str) -> str:
    """Name the release tag of a SemVer or PEP 440 version: v1.0.0-rc.3 for 1.0.0rc3."""
    return "v" + re.sub(r"(?<=\d)rc(\d+)$", r"-rc.\1", version)


def sha256_record(data: bytes) -> str:
    digest = hashlib.sha256(data).digest()
    return "sha256=" + base64.urlsafe_b64encode(digest).rstrip(b"=").decode("ascii")


def write_zip_bytes(zf: zipfile.ZipFile, arcname: str, data: bytes, *, executable: bool = False) -> Tuple[str, str, int]:
    info = zipfile.ZipInfo(arcname, date_time=(2026, 1, 1, 0, 0, 0))
    info.compress_type = zipfile.ZIP_DEFLATED
    mode = 0o755 if executable else 0o644
    info.external_attr = (0o100000 | mode) << 16
    zf.writestr(info, data)
    return arcname, sha256_record(data), len(data)


def build_go_binary(
    repo_root: Path, tag: str, goos: str, goarch: str, extra_env: Dict[str, str], out_path: Path
) -> None:
    env = os.environ.copy()
    env.update({"GOWORK": "off", "CGO_ENABLED": "0", "GOOS": goos, "GOARCH": goarch})
    env.update(extra_env)
    subprocess.run(
        [
            "go",
            "build",
            "-mod=readonly",
            "-trimpath",
            f"-ldflags=-s -w -X main.version={tag}",
            "-tags=gotreesitter_no_copyleft",
            "-o",
            str(out_path),
            "./cmd/gotreesitter",
        ],
        cwd=str(repo_root),
        env=env,
        check=True,
    )


def pack_wheel(
    repo_root: Path,
    py_dir: Path,
    version: str,
    platform_tag: str,
    binary_path: Path,
    is_windows: bool,
    out_dir: Path,
) -> Path:
    dist_info = f"gotreesitter-{version}.dist-info"
    wheel_name = f"gotreesitter-{version}-py3-none-{platform_tag}.whl"
    wheel_path = out_dir / wheel_name

    readme = (py_dir / "README.md").read_text(encoding="utf-8")
    metadata = (
        f"Metadata-Version: 2.1\n"
        f"Name: gotreesitter\n"
        f"Version: {version}\n"
        f"Summary: Parse, query, highlight, tag, outline, and rewrite source code across 200+ languages with gotreesitter\n"
        f"Home-page: https://gotreesitter.m31labs.dev\n"
        f"License: MIT\n"
        f"Requires-Python: >=3.8\n"
        f"Description-Content-Type: text/markdown\n\n"
        f"{readme}"
    ).encode("utf-8")

    wheel_meta = (
        f"Wheel-Version: 1.0\n"
        f"Generator: gotreesitter-pack-wheels\n"
        f"Root-Is-Purelib: false\n"
        f"Tag: py3-none-{platform_tag}\n"
    ).encode("utf-8")

    entry_points = b"[console_scripts]\ngotreesitter = gotreesitter.cli:main\n"

    records: List[Tuple[str, str, int]] = []
    with zipfile.ZipFile(wheel_path, "w") as zf:
        pkg_dir = py_dir / "gotreesitter"
        for src in sorted(pkg_dir.rglob("*")):
            if src.is_file() and "__pycache__" not in src.parts:
                rel = src.relative_to(py_dir).as_posix()
                records.append(write_zip_bytes(zf, rel, src.read_bytes()))

        exe_name = "gotreesitter.exe" if is_windows else "gotreesitter"
        records.append(
            write_zip_bytes(
                zf,
                f"gotreesitter/bin/{exe_name}",
                binary_path.read_bytes(),
                executable=not is_windows,
            )
        )

        # Include license notices inside dist-info.
        records.append(write_zip_bytes(zf, f"{dist_info}/LICENSE", (repo_root / "LICENSE").read_bytes()))
        records.append(
            write_zip_bytes(
                zf,
                f"{dist_info}/THIRD_PARTY_NOTICES",
                (repo_root / "THIRD_PARTY_NOTICES").read_bytes(),
            )
        )
        licenses_dir = repo_root / "licenses"
        if licenses_dir.is_dir():
            for lic in sorted(licenses_dir.rglob("*")):
                if lic.is_file():
                    rel = lic.relative_to(licenses_dir).as_posix()
                    records.append(write_zip_bytes(zf, f"{dist_info}/licenses/{rel}", lic.read_bytes()))
        records.append(write_zip_bytes(zf, f"{dist_info}/METADATA", metadata))
        records.append(write_zip_bytes(zf, f"{dist_info}/WHEEL", wheel_meta))
        records.append(write_zip_bytes(zf, f"{dist_info}/entry_points.txt", entry_points))

        record_lines = [f"{name},{digest},{size}" for name, digest, size in records]
        record_lines.append(f"{dist_info}/RECORD,,")
        write_zip_bytes(zf, f"{dist_info}/RECORD", ("\n".join(record_lines) + "\n").encode("utf-8"))

    return wheel_path


def main() -> int:
    parser = argparse.ArgumentParser(description="Build platform-tagged Python wheels for gotreesitter.")
    parser.add_argument("version", help="Release version (SemVer or PEP 440, e.g. 1.0.0-rc.3 or 1.0.0rc3)")
    parser.add_argument("output", help="Output directory for .whl files and SHA256SUMS")
    parser.add_argument("--local", action="store_true", help="Build from the local checkout")
    parser.add_argument("--targets", default="", help="Comma-separated subset of target IDs")
    args = parser.parse_args()

    if not args.local:
        raise SystemExit("Pass --local to build wheels from the current checkout")

    py_dir = Path(__file__).resolve().parent
    repo_root = py_dir.parent
    out_dir = Path(args.output).resolve()
    out_dir.mkdir(parents=True, exist_ok=True)
    for stale in out_dir.glob("gotreesitter-*.whl"):
        stale.unlink()
    stale_sums = out_dir / "SHA256SUMS"
    if stale_sums.exists():
        stale_sums.unlink()
    version = pep440_version(args.version)

    selected = TARGETS
    if args.targets:
        wanted = {t.strip() for t in args.targets.split(",") if t.strip()}
        selected = [t for t in TARGETS if t[0] in wanted]
        if not selected:
            raise SystemExit(f"No matching targets for --targets={args.targets}")

    built_bins: Dict[Tuple[str, str], Path] = {}
    wheels: List[Path] = []
    with tempfile.TemporaryDirectory(prefix="gotreesitter-whl-") as tmp:
        tmp_path = Path(tmp)
        for target_id, platform_tag, goos, goarch, extra_env in selected:
            key = (goos, goarch)
            if key not in built_bins:
                ext = ".exe" if goos == "windows" else ""
                bin_path = tmp_path / f"gotreesitter-{goos}-{goarch}{ext}"
                print(f"Building Go binary for {goos}/{goarch}...")
                build_go_binary(repo_root, release_tag(args.version), goos, goarch, extra_env, bin_path)
                built_bins[key] = bin_path
            whl = pack_wheel(
                repo_root=repo_root,
                py_dir=py_dir,
                version=version,
                platform_tag=platform_tag,
                binary_path=built_bins[key],
                is_windows=(goos == "windows"),
                out_dir=out_dir,
            )
            print(f"Packed {whl.name} ({whl.stat().st_size} bytes)")
            wheels.append(whl)

    sums = []
    for whl in sorted(wheels, key=lambda p: p.name):
        digest = hashlib.sha256(whl.read_bytes()).hexdigest()
        sums.append(f"{digest}  {whl.name}")
    (out_dir / "SHA256SUMS").write_text("\n".join(sums) + "\n", encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
