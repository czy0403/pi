#!/usr/bin/env python3
"""Unit tests for verify-gateway.py covering positive and failure cases."""

from __future__ import annotations

import importlib.util
import io
import os
import struct
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

MODULE_PATH = Path(__file__).with_name("verify-gateway.py")
spec = importlib.util.spec_from_file_location("verify_gateway", MODULE_PATH)
assert spec is not None and spec.loader is not None
vg = importlib.util.module_from_spec(spec)
sys.modules[spec.name] = vg
spec.loader.exec_module(vg)


def make_elf64(
    machine: int = 183,
    elf_type: int = 2,
    interp: str | None = None,
    needed: list[str] | None = None,
    ei_class: int = 2,
    ei_data: int = 1,
) -> bytes:
    """Build a minimal synthetic ELF64 binary for verifier unit tests."""
    payload = bytearray()
    phdrs: list[tuple[int, int, int, int, int, int, int, int]] = []

    ph_count = 1 + (1 if interp else 0) + (1 if needed else 0)
    data_start = 64 + ph_count * 56

    # Always add a PT_LOAD covering the file so virtual addresses map cleanly.
    load_index = len(phdrs)
    phdrs.append((1, 5, 0, 0x400000, 0x400000, 0, 0, 0x1000))

    if interp is not None:
        raw_interp = interp.encode("utf-8") + b"\x00"
        off = data_start + len(payload)
        payload.extend(raw_interp)
        phdrs.append((3, 4, off, 0x400000 + off, 0x400000 + off, len(raw_interp), len(raw_interp), 1))

    if needed:
        strtab = bytearray(b"\x00")
        offsets: list[int] = []
        for lib in needed:
            offsets.append(len(strtab))
            strtab.extend(lib.encode("utf-8") + b"\x00")
        strtab_off = data_start + len(payload)
        payload.extend(strtab)
        dyn_entries = [(5, 0x400000 + strtab_off)]
        for lib_off in offsets:
            dyn_entries.append((1, lib_off))
        dyn_entries.append((0, 0))
        dyn_off = data_start + len(payload)
        dyn_bytes = b"".join(struct.pack("<QQ", tag, val) for tag, val in dyn_entries)
        payload.extend(dyn_bytes)
        phdrs.append((2, 6, dyn_off, 0x400000 + dyn_off, 0x400000 + dyn_off, len(dyn_bytes), len(dyn_bytes), 8))

    total_size = data_start + len(payload)
    phdrs[load_index] = (1, 5, 0, 0x400000, 0x400000, total_size, total_size, 0x1000)

    ehdr = bytearray(64)
    ehdr[0:4] = b"\x7fELF"
    ehdr[4] = ei_class
    ehdr[5] = ei_data
    ehdr[6] = 1
    struct.pack_into("<HHIQQQIHHHHHH", ehdr, 16, elf_type, machine, 1, 0x400000, 64, 0, 0, 64, 56, len(phdrs), 0, 0, 0)

    ph_bytes = b"".join(struct.pack("<IIQQQQQQ", *p) for p in phdrs)
    return bytes(ehdr) + ph_bytes + bytes(payload)


def make_tar_bytes(entries: dict[str, tuple[bytes, int, str]]) -> io.BytesIO:
    """Create an in-memory tar stream: name -> (content, mode, kind='file'|'symlink')."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w") as tf:
        for name, (content, mode, kind) in entries.items():
            info = tarfile.TarInfo(name=name)
            info.mode = mode
            if kind == "symlink":
                info.type = tarfile.SYMTYPE
                info.linkname = "/bin/true"
                tf.addfile(info)
            else:
                info.size = len(content)
                tf.addfile(info, io.BytesIO(content))
    buf.seek(0)
    return buf


class VerifyGatewayTests(unittest.TestCase):
    def test_valid_static_arm64_and_amd64(self) -> None:
        vg.verify_elf_bytes(make_elf64(machine=183, elf_type=2), "arm64", "gateway")
        vg.verify_elf_bytes(make_elf64(machine=183, elf_type=3), "arm64", "gateway")
        vg.verify_elf_bytes(make_elf64(machine=62, elf_type=2), "amd64", "gateway")
        vg.verify_elf_bytes(make_elf64(machine=62, elf_type=3), "amd64", "gateway")

    def test_wrong_architecture_fails(self) -> None:
        with self.assertRaisesRegex(vg.VerificationError, "wrong ELF architecture"):
            vg.verify_elf_bytes(make_elf64(machine=62), "arm64", "gateway")
        with self.assertRaisesRegex(vg.VerificationError, "wrong ELF architecture"):
            vg.verify_elf_bytes(make_elf64(machine=183), "amd64", "gateway")

    def test_dynamic_interpreter_fails(self) -> None:
        bad = make_elf64(machine=183, interp="/lib/ld-linux-aarch64.so.1")
        with self.assertRaisesRegex(vg.VerificationError, "PT_INTERP=/lib/ld-linux-aarch64.so.1"):
            vg.verify_elf_bytes(bad, "arm64", "gateway")

    def test_dynamic_needed_library_fails(self) -> None:
        bad = make_elf64(machine=183, needed=["libc.so.6"])
        with self.assertRaisesRegex(vg.VerificationError, "DT_NEEDED=libc.so.6"):
            vg.verify_elf_bytes(bad, "arm64", "gateway")

    def test_invalid_and_truncated_files_fail(self) -> None:
        with self.assertRaisesRegex(vg.VerificationError, "too small"):
            vg.verify_elf_bytes(b"", "arm64", "gateway")
        with self.assertRaisesRegex(vg.VerificationError, "not an ELF binary"):
            vg.verify_elf_bytes(b"#!/bin/sh\n" + b"x" * 64, "arm64", "gateway")
        with self.assertRaisesRegex(vg.VerificationError, "truncated ELF program header"):
            vg.verify_elf_bytes(make_elf64(machine=183)[:80], "arm64", "gateway")

    def test_missing_binary_in_dir_fails(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            valid = make_elf64(machine=183)
            for name in ("gateway", "mdns", "egress"):
                path = root / name
                path.write_bytes(valid)
                path.chmod(0o755)
            with self.assertRaisesRegex(vg.VerificationError, "provisioner: missing binary"):
                vg.verify_binary_dir(root, "arm64", check_mode=os.name != "nt")

    def test_tar_stream_checks_missing_mode_symlink_and_valid(self) -> None:
        valid = make_elf64(machine=183)
        ok_tar = make_tar_bytes({name: (valid, 0o755, "file") for name in vg.REQUIRED_BINARIES})
        self.assertEqual(
            vg.verify_tar_stream(ok_tar, "arm64"),
            ["/gateway", "/mdns", "/egress", "/provisioner"],
        )

        missing_tar = make_tar_bytes({name: (valid, 0o755, "file") for name in ("gateway", "mdns", "egress")})
        with self.assertRaisesRegex(vg.VerificationError, "/provisioner: missing"):
            vg.verify_tar_stream(missing_tar, "arm64")

        noexec_tar = make_tar_bytes(
            {
                "gateway": (valid, 0o644, "file"),
                "mdns": (valid, 0o755, "file"),
                "egress": (valid, 0o755, "file"),
                "provisioner": (valid, 0o755, "file"),
            }
        )
        with self.assertRaisesRegex(vg.VerificationError, "/gateway: not executable"):
            vg.verify_tar_stream(noexec_tar, "arm64")

        symlink_tar = make_tar_bytes(
            {
                "gateway": (valid, 0o755, "file"),
                "mdns": (b"", 0o777, "symlink"),
                "egress": (valid, 0o755, "file"),
                "provisioner": (valid, 0o755, "file"),
            }
        )
        with self.assertRaisesRegex(vg.VerificationError, "/mdns: link entry is not allowed"):
            vg.verify_tar_stream(symlink_tar, "arm64")

    def test_compose_entrypoint_consistency(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            compose = Path(tmp) / "docker-compose.yml"
            compose.write_text(
                """
services:
  gateway:
    image: vi-roam-gateway:test
  egress:
    image: vi-roam-gateway:test
    entrypoint: ["/egress"]
  discovery:
    image: vi-roam-gateway:test
    entrypoint: ["/mdns"]
  provisioner:
    image: vi-roam-gateway:test
    entrypoint: ["/provisioner"]
""",
                encoding="utf-8",
            )
            res = vg.verify_compose_entrypoints(compose, ["/gateway"], {"/gateway", "/mdns", "/egress", "/provisioner"})
            self.assertEqual(res["egress"], "/egress")

            compose.write_text(
                compose.read_text(encoding="utf-8").replace('["/egress"]', '["/missing"]'),
                encoding="utf-8",
            )
            with self.assertRaisesRegex(vg.VerificationError, "entrypoint '/missing'"):
                vg.verify_compose_entrypoints(compose, ["/gateway"], {"/gateway", "/egress", "/mdns", "/provisioner"})

    def test_multi_arch_compose_entrypoint_consistency(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            compose = Path(tmp) / "docker-compose.yml"
            compose.write_text(
                """
services:
  gateway-amd:
    image: vi-roam-gateway:amd
  egress-amd:
    image: vi-roam-gateway:amd
    entrypoint: ["/egress"]
  discovery-amd:
    image: vi-roam-gateway:amd
    entrypoint: ["/mdns"]
  provisioner-amd:
    image: vi-roam-gateway:amd
    entrypoint: ["/provisioner"]
  gateway-arm:
    image: vi-roam-gateway:arm
  egress-arm:
    image: vi-roam-gateway:arm
    entrypoint: ["/egress"]
  discovery-arm:
    image: vi-roam-gateway:arm
    entrypoint: ["/mdns"]
  provisioner-arm:
    image: vi-roam-gateway:arm
    entrypoint: ["/provisioner"]
""",
                encoding="utf-8",
            )
            bins = {"/gateway", "/mdns", "/egress", "/provisioner"}
            res_amd = vg.verify_compose_entrypoints(compose, ["/gateway"], bins, arch="amd64")
            self.assertEqual(res_amd["discovery-amd"], "/mdns")
            res_arm = vg.verify_compose_entrypoints(compose, ["/gateway"], bins, arch="arm64")
            self.assertEqual(res_arm["provisioner-arm"], "/provisioner")

    def test_non_executable_file_fails_on_posix(self) -> None:
        if os.name == "nt":
            self.skipTest("POSIX execute bits are not enforced directly on Windows filesystems")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            valid = make_elf64(machine=183)
            for name in vg.REQUIRED_BINARIES:
                path = root / name
                path.write_bytes(valid)
                path.chmod(0o644 if name == "egress" else 0o755)
            with self.assertRaisesRegex(vg.VerificationError, "egress: binary is not executable"):
                vg.verify_binary_dir(root, "arm64", check_mode=True)


if __name__ == "__main__":
    unittest.main()
