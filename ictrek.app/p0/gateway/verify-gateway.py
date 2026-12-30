#!/usr/bin/env python3
"""Verify Vi Roam Gateway binaries and FROM scratch images before packaging.

Checks ELF architecture, static linkage (no PT_INTERP, no DT_NEEDED), file type,
executable mode bits, Compose entrypoint consistency, and optional scratch-mode
startup smoke execution.
"""

from __future__ import annotations

import argparse
import io
import json
import os
import platform
import re
import secrets
import stat
import struct
import subprocess
import sys
import tarfile
from pathlib import Path

REQUIRED_BINARIES = ("gateway", "mdns", "egress", "provisioner")

ARCH_TO_ELF_MACHINE = {
    "arm64": 183,  # EM_AARCH64
    "amd64": 62,   # EM_X86_64
}

ELF_MACHINE_NAMES = {
    183: "arm64 (EM_AARCH64)",
    62: "amd64 (EM_X86_64)",
    3: "386 (EM_386)",
    40: "arm (EM_ARM)",
}

ELF_MAGIC = b"\x7fELF"
ELFCLASS64 = 2
ELFDATA2LSB = 1
ET_EXEC = 2
ET_DYN = 3
PT_LOAD = 1
PT_DYNAMIC = 2
PT_INTERP = 3
DT_NULL = 0
DT_NEEDED = 1
DT_STRTAB = 5

EXEC_ERROR_RE = re.compile(
    r"exec\s+\S+:.*(no such file or directory|exec format error|permission denied|not found)",
    re.IGNORECASE,
)


class VerificationError(ValueError):
    """Raised when a Gateway binary, image, or Compose contract fails checks."""


def normalize_arch(raw: str) -> str:
    value = raw.strip().lower()
    mapping = {
        "arm64": "arm64",
        "aarch64": "arm64",
        "amd64": "amd64",
        "x86_64": "amd64",
    }
    if value not in mapping:
        raise VerificationError(f"unsupported architecture: {raw!r} (expected arm64 or amd64)")
    return mapping[value]


def _read_cstring(data: bytes, offset: int) -> str:
    if offset < 0 or offset >= len(data):
        return f"<out-of-bounds offset {offset}>"
    end = data.find(b"\x00", offset)
    if end == -1:
        end = len(data)
    return data[offset:end].decode("utf-8", errors="replace")


def _vaddr_to_offset(vaddr: int, load_segments: list[tuple[int, int, int]]) -> int | None:
    for seg_vaddr, seg_offset, seg_filesz in load_segments:
        if seg_vaddr <= vaddr < seg_vaddr + seg_filesz:
            return seg_offset + (vaddr - seg_vaddr)
    return None


def verify_elf_bytes(data: bytes, arch: str, label: str) -> None:
    """Validate that `data` is a statically linked ELF64 binary for `arch`."""
    expected_arch = normalize_arch(arch)
    expected_machine = ARCH_TO_ELF_MACHINE[expected_arch]

    if len(data) < 64:
        raise VerificationError(f"{label}: file too small to be an ELF64 binary ({len(data)} bytes)")
    if data[:4] != ELF_MAGIC:
        raise VerificationError(f"{label}: not an ELF binary (missing magic bytes)")
    if data[4] != ELFCLASS64:
        raise VerificationError(f"{label}: expected 64-bit ELF (ELFCLASS64), got class {data[4]}")
    if data[5] != ELFDATA2LSB:
        raise VerificationError(f"{label}: expected little-endian ELF (ELFDATA2LSB), got data {data[5]}")

    e_type, e_machine = struct.unpack_from("<HH", data, 16)
    e_phoff = struct.unpack_from("<Q", data, 32)[0]
    e_phentsize, e_phnum = struct.unpack_from("<HH", data, 54)

    if e_type not in (ET_EXEC, ET_DYN):
        raise VerificationError(f"{label}: unexpected ELF type {e_type} (expected ET_EXEC or ET_DYN)")
    if e_machine != expected_machine:
        actual = ELF_MACHINE_NAMES.get(e_machine, f"machine={e_machine}")
        raise VerificationError(
            f"{label}: wrong ELF architecture: got {actual}, expected {ELF_MACHINE_NAMES[expected_machine]}"
        )
    if e_phnum == 0 or e_phentsize < 56:
        raise VerificationError(f"{label}: invalid ELF program header table (phnum={e_phnum}, phentsize={e_phentsize})")
    ph_end = e_phoff + e_phnum * e_phentsize
    if ph_end > len(data):
        raise VerificationError(f"{label}: truncated ELF program header table ({ph_end} > {len(data)})")

    load_segments: list[tuple[int, int, int]] = []
    dynamic_segments: list[tuple[int, int]] = []
    interp_paths: list[str] = []

    for idx in range(e_phnum):
        base = e_phoff + idx * e_phentsize
        p_type, _p_flags, p_offset, p_vaddr, _p_paddr, p_filesz, _p_memsz, _p_align = struct.unpack_from(
            "<IIQQQQQQ", data, base
        )
        if p_offset + p_filesz > len(data):
            raise VerificationError(f"{label}: truncated program segment {idx} (type={p_type})")
        if p_type == PT_LOAD:
            load_segments.append((p_vaddr, p_offset, p_filesz))
        elif p_type == PT_INTERP:
            raw = data[p_offset : p_offset + p_filesz].split(b"\x00", 1)[0]
            interp_paths.append(raw.decode("utf-8", errors="replace"))
        elif p_type == PT_DYNAMIC:
            dynamic_segments.append((p_offset, p_filesz))

    if interp_paths:
        joined = ", ".join(interp_paths)
        raise VerificationError(
            f"{label}: dynamically linked (PT_INTERP={joined}); FROM scratch requires CGO_ENABLED=0 static binaries"
        )

    needed_libs: list[str] = []
    for dyn_offset, dyn_size in dynamic_segments:
        if dyn_size % 16 != 0:
            raise VerificationError(f"{label}: malformed PT_DYNAMIC segment size ({dyn_size})")
        strtab_vaddr: int | None = None
        needed_offsets: list[int] = []
        for pos in range(dyn_offset, dyn_offset + dyn_size, 16):
            d_tag, d_val = struct.unpack_from("<QQ", data, pos)
            if d_tag == DT_NULL:
                break
            if d_tag == DT_STRTAB:
                strtab_vaddr = d_val
            elif d_tag == DT_NEEDED:
                needed_offsets.append(d_val)
        if needed_offsets:
            strtab_off = _vaddr_to_offset(strtab_vaddr, load_segments) if strtab_vaddr is not None else None
            for off in needed_offsets:
                if strtab_off is not None:
                    needed_libs.append(_read_cstring(data, strtab_off + off))
                else:
                    needed_libs.append(f"<DT_NEEDED strtab-offset={off}>")

    if needed_libs:
        joined = ", ".join(needed_libs)
        raise VerificationError(
            f"{label}: dynamic library dependencies forbidden in FROM scratch image (DT_NEEDED={joined})"
        )


def verify_binary_dir(
    directory: Path,
    arch: str,
    required: tuple[str, ...] = REQUIRED_BINARIES,
    check_mode: bool = True,
) -> list[str]:
    """Verify required binaries inside a host directory."""
    expected_arch = normalize_arch(arch)
    verified: list[str] = []
    for name in required:
        path = directory / name
        if not path.exists() and not path.is_symlink():
            raise VerificationError(f"{name}: missing binary at {path}")
        st = path.lstat()
        if stat.S_ISLNK(st.st_mode):
            raise VerificationError(f"{name}: symlink is not allowed ({path})")
        if not stat.S_ISREG(st.st_mode):
            raise VerificationError(f"{name}: not a regular file ({path})")
        if check_mode and (st.st_mode & 0o111) == 0:
            raise VerificationError(f"{name}: binary is not executable (mode={oct(st.st_mode & 0o777)})")
        data = path.read_bytes()
        verify_elf_bytes(data, expected_arch, f"{name}")
        verified.append(f"/{name}")
    return verified


def verify_tar_stream(
    stream: io.BufferedIOBase | io.RawIOBase,
    arch: str,
    required: tuple[str, ...] = REQUIRED_BINARIES,
) -> list[str]:
    """Verify required binaries directly from an exported Docker container tar stream."""
    expected_arch = normalize_arch(arch)
    wanted = {name: f"/{name}" for name in required}
    found: dict[str, tuple[tarfile.TarInfo, bytes]] = {}

    with tarfile.open(fileobj=stream, mode="r|*") as archive:
        for member in archive:
            norm = member.name.lstrip("./")
            if norm not in wanted:
                continue
            if member.issym() or member.islnk():
                raise VerificationError(f"/{norm}: link entry is not allowed in Gateway image")
            if not member.isfile():
                raise VerificationError(f"/{norm}: not a regular file in Gateway image")
            extracted = archive.extractfile(member)
            data = extracted.read() if extracted is not None else b""
            found[norm] = (member, data)

    verified: list[str] = []
    for name in required:
        if name not in found:
            raise VerificationError(f"/{name}: missing from Gateway image")
        info, data = found[name]
        if (info.mode & 0o111) == 0:
            raise VerificationError(f"/{name}: not executable in Gateway image (mode={oct(info.mode & 0o777)})")
        verify_elf_bytes(data, expected_arch, f"/{name}")
        verified.append(f"/{name}")
    return verified


def _normalize_entrypoint(value: object, label: str) -> list[str]:
    if isinstance(value, str) and value.strip():
        return [value.strip()]
    if isinstance(value, list) and value and all(isinstance(item, str) and item.strip() for item in value):
        return list(value)
    raise VerificationError(f"{label}: missing or invalid entrypoint ({value!r})")


def verify_compose_entrypoints(
    compose_path: Path,
    image_entrypoint: list[str],
    available_binaries: set[str],
    arch: str | None = None,
) -> dict[str, str]:
    """Ensure Gateway-image Compose services match verified image binaries.

    Supports both single-profile Compose (`gateway`, `egress`, `discovery`,
    `provisioner`) and multi-profile Compose (`gateway-amd`/`gateway-arm`, etc.).
    """
    import yaml

    data = yaml.safe_load(compose_path.read_text(encoding="utf-8"))
    services = data.get("services") if isinstance(data, dict) else None
    if not isinstance(services, dict):
        raise VerificationError(f"{compose_path}: missing services")

    suffix_candidates: list[str] = []
    if arch is not None:
        norm_arch = normalize_arch(arch)
        suffix_candidates.append("-amd" if norm_arch == "amd64" else "-arm")

    gateway_svc_name: str | None = None
    suffix = ""
    if "gateway" in services:
        gateway_svc_name = "gateway"
    else:
        for cand in suffix_candidates:
            if f"gateway{cand}" in services:
                gateway_svc_name = f"gateway{cand}"
                suffix = cand
                break
        if gateway_svc_name is None:
            for cand in ("-amd", "-arm"):
                if f"gateway{cand}" in services:
                    gateway_svc_name = f"gateway{cand}"
                    suffix = cand
                    break

    if gateway_svc_name is None:
        raise VerificationError(f"{compose_path}: missing services.gateway (or gateway-amd/gateway-arm)")

    gateway_image = services[gateway_svc_name].get("image")
    if not gateway_image:
        raise VerificationError(f"{compose_path}: services.{gateway_svc_name} missing image")

    service_entries: dict[str, str] = {}
    for svc_name, svc in services.items():
        if not isinstance(svc, dict) or svc.get("image") != gateway_image:
            continue
        if suffix and not svc_name.endswith(suffix):
            continue
        raw_ep = svc.get("entrypoint", image_entrypoint)
        ep = _normalize_entrypoint(raw_ep, f"{compose_path}:{svc_name}")
        exe = ep[0]
        if exe not in available_binaries:
            allowed = ", ".join(sorted(available_binaries))
            raise VerificationError(
                f"{compose_path}:{svc_name}: entrypoint {exe!r} is not a verified Gateway binary ({allowed})"
            )
        service_entries[svc_name] = exe

    for base_svc in ("gateway", "egress", "discovery", "provisioner"):
        expected_svc = f"{base_svc}{suffix}"
        if expected_svc not in service_entries:
            raise VerificationError(
                f"{compose_path}: expected service {expected_svc!r} to share the Gateway image"
            )
    return service_entries


def _run_docker(args: list[str], timeout: int = 30) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["docker", *args],
        text=True,
        capture_output=True,
        timeout=timeout,
        check=False,
    )


def verify_scratch_execution(image: str, entrypoints: tuple[str, ...], timeout: int = 4) -> None:
    """Confirm each binary can actually execute inside the FROM scratch container.

    Binaries that exit promptly due to missing runtime config (rc=1) or that
    stay alive cleanly as a daemon (e.g. /mdns waiting for a LAN interface) both
    prove successful static execve in FROM scratch. Exec/loader errors, signal
    crashes (rc>=128), and rc in (126, 127, 255) fail verification.
    """
    for exe in entrypoints:
        cname = f"vr-gw-verify-{secrets.token_hex(6)}"
        try:
            proc = _run_docker(
                [
                    "run",
                    "--rm",
                    "--name",
                    cname,
                    "--pull=never",
                    "--network",
                    "none",
                    "--read-only",
                    "--cap-drop",
                    "ALL",
                    "--security-opt",
                    "no-new-privileges:true",
                    "--entrypoint",
                    exe,
                    image,
                ],
                timeout=timeout,
            )
        except subprocess.TimeoutExpired as exc:
            logs_proc = _run_docker(["logs", cname], timeout=5)
            _run_docker(["rm", "-f", cname], timeout=10)
            combined = f"{exc.stdout or ''}\n{exc.stderr or ''}\n{logs_proc.stdout}\n{logs_proc.stderr}".strip()
            if EXEC_ERROR_RE.search(combined):
                raise VerificationError(f"{exe}: failed to execute in FROM scratch image: {combined}") from exc
            # Daemon stayed alive cleanly without exec error or signal crash.
            continue

        combined = f"{proc.stdout}\n{proc.stderr}".strip()
        if EXEC_ERROR_RE.search(combined) or proc.returncode in (126, 127, 255) or proc.returncode >= 128 or proc.returncode < 0:
            raise VerificationError(
                f"{exe}: failed to execute in FROM scratch image (rc={proc.returncode}): {combined or '<no output>'}"
            )


def _host_arch() -> str | None:
    machine = platform.machine().lower()
    if machine in ("arm64", "aarch64"):
        return "arm64"
    if machine in ("amd64", "x86_64"):
        return "amd64"
    return None


def verify_image(
    image: str,
    arch: str,
    compose_path: Path | None = None,
    skip_exec: bool = False,
) -> None:
    expected_arch = normalize_arch(arch)
    inspect_proc = _run_docker(["image", "inspect", image])
    if inspect_proc.returncode != 0:
        raise VerificationError(f"{image}: docker image inspect failed: {inspect_proc.stderr.strip()}")
    inspected = json.loads(inspect_proc.stdout)
    if not inspected:
        raise VerificationError(f"{image}: empty inspect result")
    meta = inspected[0]
    if meta.get("Os") != "linux":
        raise VerificationError(f"{image}: expected OS linux, got {meta.get('Os')!r}")
    if meta.get("Architecture") != expected_arch:
        raise VerificationError(
            f"{image}: wrong image architecture: got {meta.get('Architecture')!r}, expected {expected_arch!r}"
        )
    image_entrypoint = _normalize_entrypoint((meta.get("Config") or {}).get("Entrypoint"), f"{image}:Config.Entrypoint")
    if image_entrypoint[0] != "/gateway":
        raise VerificationError(
            f"{image}: expected image entrypoint ['/gateway'], got {image_entrypoint!r}"
        )

    create_proc = _run_docker(["create", "--network", "none", "--entrypoint", "/gateway", image])
    if create_proc.returncode != 0:
        raise VerificationError(f"{image}: docker create failed: {create_proc.stderr.strip()}")
    cid = create_proc.stdout.strip()
    try:
        export_proc = subprocess.Popen(
            ["docker", "export", cid],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        assert export_proc.stdout is not None and export_proc.stderr is not None
        try:
            verified_paths = verify_tar_stream(export_proc.stdout, expected_arch, REQUIRED_BINARIES)
        finally:
            stderr_bytes = export_proc.stderr.read()
            export_proc.stdout.close()
            export_rc = export_proc.wait(timeout=30)
        if export_rc != 0:
            raise VerificationError(f"{image}: docker export failed: {stderr_bytes.decode('utf-8', errors='replace').strip()}")
    finally:
        _run_docker(["rm", "-f", cid])

    if compose_path is not None:
        service_entries = verify_compose_entrypoints(
            compose_path, image_entrypoint, set(verified_paths), arch=expected_arch
        )
        exec_targets = tuple(dict.fromkeys([image_entrypoint[0], *service_entries.values()]))
    else:
        exec_targets = tuple(verified_paths)

    if skip_exec:
        print(f"verified {image} ({expected_arch}) static binaries and entrypoints (exec check skipped)")
        return

    host = _host_arch()
    if host is not None and host != expected_arch:
        print(
            f"verified {image} ({expected_arch}) static binaries and entrypoints "
            f"(host is {host}; pass --skip-exec explicitly for cross-arch builds)"
        )
        raise VerificationError(
            f"{image}: cannot run scratch smoke test for {expected_arch} on {host} host without --skip-exec"
        )

    verify_scratch_execution(image, exec_targets)
    print(f"verified {image} ({expected_arch}): {', '.join(verified_paths)} static + executable + scratch-ok")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Verify Vi Roam Gateway static binaries and scratch image.")
    sub = parser.add_subparsers(dest="command", required=True)

    p_bins = sub.add_parser("binaries", help="Verify staged Gateway binaries on disk.")
    p_bins.add_argument("directory", type=Path)
    p_bins.add_argument("--arch", required=True, help="Target architecture: arm64 or amd64")

    p_img = sub.add_parser("image", help="Verify a built Gateway Docker image.")
    p_img.add_argument("image", help="Docker image tag or ID")
    p_img.add_argument("--arch", required=True, help="Target architecture: arm64 or amd64")
    p_img.add_argument("--compose", type=Path, help="Optional docker-compose.yml for entrypoint consistency check")
    p_img.add_argument("--skip-exec", action="store_true", help="Skip scratch execution smoke test")

    args = parser.parse_args(argv)
    try:
        if args.command == "binaries":
            paths = verify_binary_dir(args.directory, args.arch)
            print(f"verified binaries ({normalize_arch(args.arch)}): {', '.join(paths)}")
        elif args.command == "image":
            verify_image(args.image, args.arch, compose_path=args.compose, skip_exec=args.skip_exec)
    except VerificationError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
