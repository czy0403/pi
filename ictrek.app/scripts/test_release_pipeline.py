#!/usr/bin/env python3
"""Unit tests for Vi Roam P4.3 release pipeline scripts and workflow."""
from __future__ import annotations

import importlib.util
import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

SCRIPTS_DIR = Path(__file__).resolve().parent
APP_DIR = SCRIPTS_DIR.parent
REPO_ROOT = APP_DIR.parent
WORKFLOW_PATH = REPO_ROOT / ".github" / "workflows" / "vos-release.yml"
FEISHU_SCRIPT = SCRIPTS_DIR / "feishu_release.py"
BUILD_SCRIPT = SCRIPTS_DIR / "build_images.sh"
UPDATE_VERSION_SCRIPT = SCRIPTS_DIR / "update_version.sh"

SPEC = importlib.util.spec_from_file_location("feishu_release", FEISHU_SCRIPT)
assert SPEC is not None and SPEC.loader is not None
feishu_release = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(feishu_release)


def run_bash(script: Path, *args: str, cwd: Path | None = None, env: dict[str, str] | None = None) -> subprocess.CompletedProcess[str]:
    merged_env = dict(os.environ)
    if env:
        merged_env.update(env)
    return subprocess.run(
        ["bash", str(script), *args],
        cwd=str(cwd or REPO_ROOT),
        env=merged_env,
        text=True,
        capture_output=True,
        check=False,
    )


class TestFeishuReleaseHelpers(unittest.TestCase):
    def test_col_name(self) -> None:
        self.assertEqual(feishu_release.col_name(1), "A")
        self.assertEqual(feishu_release.col_name(26), "Z")
        self.assertEqual(feishu_release.col_name(27), "AA")
        self.assertEqual(feishu_release.col_name(52), "AZ")
        self.assertEqual(feishu_release.col_name(53), "BA")
        with self.assertRaises(ValueError):
            feishu_release.col_name(0)

    def test_resolve_component_column_reuses_existing(self) -> None:
        headers = ["date", "weknora", "vi-roam-gateway", "vi-roam"]
        repos = ["", "r1", "r2", "r3"]
        self.assertEqual(feishu_release.resolve_component_column(headers, repos, "vi-roam-gateway"), (3, True))
        self.assertEqual(feishu_release.resolve_component_column(headers, repos, "vi-roam"), (4, True))

    def test_resolve_component_column_stops_at_hole(self) -> None:
        headers = ["date", "weknora", "v-scheduler", "", "stray-far-col"]
        repos = ["", "r1", "r2", "", "r-stray"]
        # Must append at column D (index 4), never skip the hole to column F.
        self.assertEqual(feishu_release.resolve_component_column(headers, repos, "vi-roam"), (4, False))

    def test_normalize_and_find_date_row(self) -> None:
        self.assertEqual(feishu_release.normalize_date_cell("20261230"), "20261230")
        self.assertEqual(feishu_release.normalize_date_cell("2026-12-30"), "20261230")
        self.assertEqual(feishu_release.normalize_date_cell("bad"), "")
        rows = [["20261231"], ["2026-12-30"], ["20261229"]]
        self.assertEqual(feishu_release.find_date_row(rows, "20261230"), (5, True))
        self.assertEqual(feishu_release.find_date_row(rows, "20261231"), (4, False))
        self.assertEqual(feishu_release.find_date_row(rows, "20261228"), (None, False))

    def test_rejects_readonly_components_creds(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp) / ".feishu.components.json"
            p.write_text(json.dumps({"feishu_app_id": "id", "feishu_app_secret": "sec"}), encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "read-only packaging credentials"):
                feishu_release.load_write_credentials(p)

    def test_missing_cred_fields_never_leak_secret(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            p = Path(tmp) / ".feishu.json"
            p.write_text(json.dumps({"feishu_app_id": "super-secret-id-value"}), encoding="utf-8")
            with self.assertRaises(ValueError) as ctx:
                feishu_release.load_write_credentials(p)
            self.assertIn("feishu_app_secret", str(ctx.exception))
            self.assertNotIn("super-secret-id-value", str(ctx.exception))

    def test_dry_run_cli_and_rejects_latest(self) -> None:
        ok = subprocess.run(
            [
                "python3",
                str(FEISHU_SCRIPT),
                "--sheet",
                "AMD_with_cuda",
                "--component",
                "vi-roam-gateway",
                "--tag",
                "amd_0.1.0",
                "--date",
                "2026-12-30",
                "--dry-run",
            ],
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertEqual(ok.returncode, 0, ok.stderr)
        self.assertIn("date=20261230", ok.stdout)
        self.assertIn("swr.cn-southwest-2.myhuaweicloud.com/ictrek/vi-roam-gateway:amd_0.1.0", ok.stdout)

        bad = subprocess.run(
            [
                "python3",
                str(FEISHU_SCRIPT),
                "--sheet",
                "AMD_with_cuda",
                "--component",
                "vi-roam",
                "--tag",
                "latest",
                "--dry-run",
            ],
            text=True,
            capture_output=True,
            check=False,
        )
        self.assertNotEqual(bad.returncode, 0)


class TestBuildImagesScript(unittest.TestCase):
    def test_dry_run_defaults_and_component_selection(self) -> None:
        res_amd = run_bash(BUILD_SCRIPT, "--target", "amd", "--version", "0.1.0", "--dry-run")
        self.assertEqual(res_amd.returncode, 0, res_amd.stderr)
        self.assertIn("sheets=AMD_with_cuda", res_amd.stdout)
        self.assertIn("build-gateway.sh --arch amd64 swr.cn-southwest-2.myhuaweicloud.com/ictrek/vi-roam-gateway:amd_0.1.0", res_amd.stdout)
        self.assertIn("vi-roam:amd_0.1.0", res_amd.stdout)

        res_arm = run_bash(
            BUILD_SCRIPT,
            "--target",
            "arm",
            "--gateway-only",
            "--push",
            "--feishu",
            "--version",
            "0.1.0",
            "--dry-run",
        )
        self.assertEqual(res_arm.returncode, 0, res_arm.stderr)
        self.assertIn("sheets=ARM_with_cuda", res_arm.stdout)
        self.assertIn("docker push swr.cn-southwest-2.myhuaweicloud.com/ictrek/vi-roam-gateway:arm_0.1.0", res_arm.stdout)
        self.assertIn("docker manifest inspect", res_arm.stdout)
        self.assertIn("component=vi-roam-gateway", res_arm.stdout)
        self.assertNotIn("vi-roam:arm_0.1.0", res_arm.stdout)

    def test_rejects_feishu_without_push_and_mutable_tag(self) -> None:
        no_push = run_bash(BUILD_SCRIPT, "--target", "arm", "--feishu", "--dry-run")
        self.assertNotEqual(no_push.returncode, 0)
        self.assertIn("requires --push or --feishu-only", no_push.stderr)

        latest = run_bash(BUILD_SCRIPT, "--target", "arm", "--tag", "latest", "--dry-run")
        self.assertNotEqual(latest.returncode, 0)

    def test_rejects_host_arch_mismatch(self) -> None:
        machine = os.uname().machine if hasattr(os, "uname") else ""
        wrong_target = "amd" if machine == "aarch64" else "arm"
        if machine in ("aarch64", "x86_64"):
            res = run_bash(BUILD_SCRIPT, "--target", wrong_target, "--version", "0.1.0")
            self.assertNotEqual(res.returncode, 0)
            self.assertIn("requires", res.stderr)


class TestUpdateVersionScript(unittest.TestCase):
    def _make_repo(self, root: Path, version: str = "0.1.0") -> tuple[Path, Path]:
        origin = root / "origin.git"
        work = root / "work"
        subprocess.run(["git", "init", "--bare", str(origin)], check=True, capture_output=True)
        work.mkdir()
        subprocess.run(["git", "init", "-b", "main", str(work)], check=True, capture_output=True)
        subprocess.run(["git", "-C", str(work), "config", "user.name", "Test User"], check=True)
        subprocess.run(["git", "-C", str(work), "config", "user.email", "test@example.com"], check=True)
        subprocess.run(["git", "-C", str(work), "remote", "add", "origin", str(origin)], check=True)
        (work / "ictrek.app" / "scripts").mkdir(parents=True)
        shutil.copy2(UPDATE_VERSION_SCRIPT, work / "ictrek.app" / "scripts" / "update_version.sh")
        (work / "ictrek.app" / "VERSION").write_text(f"{version}\n", encoding="utf-8")
        subprocess.run(["git", "-C", str(work), "add", "."], check=True)
        subprocess.run(["git", "-C", str(work), "commit", "-m", "init"], check=True, capture_output=True)
        subprocess.run(["git", "-C", str(work), "push", "-u", "origin", "main"], check=True, capture_output=True)
        return work, origin

    def test_print_and_bump_modes(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work, origin = self._make_repo(Path(tmp), "0.1.0")
            script = work / "ictrek.app" / "scripts" / "update_version.sh"

            p_cur = run_bash(script, "current", "--print", cwd=work)
            self.assertEqual(p_cur.stdout.strip(), "0.1.0 vos-vi-roam-v0.1.0")

            # Initial release with `current` creates NO empty commit and pushes ONLY trigger tag.
            cur = run_bash(script, "current", cwd=work)
            self.assertEqual(cur.returncode, 0, cur.stderr)
            tags = subprocess.check_output(["git", "-C", str(origin), "tag", "-l"], text=True).splitlines()
            self.assertEqual(tags, ["vos-vi-roam-v0.1.0"])
            log_count = subprocess.check_output(["git", "-C", str(work), "rev-list", "--count", "HEAD"], text=True).strip()
            self.assertEqual(log_count, "1")

            # Patch bump writes VERSION, commits once, pushes ONLY trigger tag (never v0.1.1).
            pat = run_bash(script, "patch", cwd=work)
            self.assertEqual(pat.returncode, 0, pat.stderr)
            self.assertEqual((work / "ictrek.app" / "VERSION").read_text(encoding="utf-8").strip(), "0.1.1")
            tags = sorted(subprocess.check_output(["git", "-C", str(origin), "tag", "-l"], text=True).splitlines())
            self.assertEqual(tags, ["vos-vi-roam-v0.1.0", "vos-vi-roam-v0.1.1"])

    def test_rejects_dirty_worktree_and_existing_tags(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            work, origin = self._make_repo(Path(tmp), "0.1.0")
            script = work / "ictrek.app" / "scripts" / "update_version.sh"

            (work / "dirty.txt").write_text("x", encoding="utf-8")
            dirty = run_bash(script, "current", cwd=work)
            self.assertNotEqual(dirty.returncode, 0)
            self.assertIn("not clean", dirty.stderr)
            (work / "dirty.txt").unlink()

            # Block when public tag v0.1.0 already exists on origin.
            subprocess.run(["git", "-C", str(work), "tag", "v0.1.0"], check=True)
            subprocess.run(["git", "-C", str(work), "push", "origin", "v0.1.0"], check=True, capture_output=True)
            subprocess.run(["git", "-C", str(work), "tag", "-d", "v0.1.0"], check=True, capture_output=True)
            blocked = run_bash(script, "current", cwd=work)
            self.assertNotEqual(blocked.returncode, 0)
            self.assertIn("remote tag already exists", blocked.stderr)


class TestVosReleaseWorkflow(unittest.TestCase):
    def test_workflow_contract(self) -> None:
        text = WORKFLOW_PATH.read_text(encoding="utf-8")
        self.assertNotIn("\r", text)
        wf = yaml.safe_load(text)

        self.assertEqual(wf[True]["push"]["tags"], ["vos-vi-roam-v*"])
        self.assertEqual(wf["permissions"], {"contents": "read"})

        release = wf["jobs"]["release"]
        self.assertEqual(release["permissions"], {"contents": "write"})
        self.assertIn("store_version", release["outputs"])
        self.assertIn("app_id", release["outputs"])

        meta_step = next(s for s in release["steps"] if s.get("id") == "meta")
        self.assertEqual(meta_step["env"]["PREFIX"], "vos-vi-roam-v")
        self.assertIn("PREFIX: vos-vi-roam-v", text)
        self.assertIn("ictrek.app/scripts/package.sh", text)
        self.assertIn("REQUIRE_DOCKER_CONFIG", text)
        self.assertIn(".feishu.components.json", text)
        self.assertIn("Upstream Pi Roam version", text)
        self.assertIn("Source commit", text)
        self.assertNotIn("STORE_PAT", text)

        appstore = wf["jobs"]["appstore"]
        self.assertEqual(appstore["needs"], "release")
        self.assertEqual(appstore["permissions"], {"contents": "write"})
        self.assertEqual(
            appstore["steps"][0]["uses"],
            "ictrektech/V-Scheduler/.github/actions/request-vos@5cb416b2d000f2af687a999d03a5f7c2411360d5",
        )
        self.assertEqual(
            appstore["steps"][0]["with"],
            {
                "app-id": "${{ needs.release.outputs.app_id }}",
                "version": "${{ needs.release.outputs.store_version }}",
            },
        )


if __name__ == "__main__":
    unittest.main()
