"""Exercise local packaging without writing to a real checkout or invoking Infra."""

import hashlib
import json
import os
import subprocess
import tempfile
import threading
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

import package_release as release


class DependencyTest(unittest.TestCase):
    def test_infra_proxy_and_private_checksums(self) -> None:
        policy = {
            "GOPROXY": "https://modules.example.invalid/go",
            "GONOPROXY": "none",
            "GONOSUMDB": "github.com/DADAFSAF/yi",
            "GOVCS": "*:off",
        }
        with (
            patch.dict(os.environ, policy),
            patch.object(
                release.subprocess,
                "run",
                return_value=subprocess.CompletedProcess(["go"], 0, stderr=b""),
            ) as run,
        ):
            offline = release.prepare_dependencies("go", "amd64")
            env = run.call_args.kwargs["env"]
            for key in ("GOPROXY", "GONOPROXY", "GOVCS"):
                self.assertEqual(env[key], policy[key])
            self.assertEqual(
                env["GONOSUMDB"],
                "github.com/DADAFSAF/yi,github.com/DADAFSAF/yxqdlkaf-sdk",
            )
            self.assertEqual(offline["GOPROXY"], "off")

    def test_retry_only_timeouts(self) -> None:
        timeout = subprocess.TimeoutExpired("go", 90)
        ok = subprocess.CompletedProcess(["go"], 0, stderr=b"")
        with patch.object(release.subprocess, "run", side_effect=[timeout, ok]) as run:
            env = release.prepare_dependencies("go", "amd64")
            self.assertEqual(run.call_count, 2)
            self.assertEqual(env["GOPROXY"], "off")
            self.assertEqual(env["GONOPROXY"], "none")
            self.assertEqual(env["GOWORK"], "off")
            self.assertIn("github.com/DADAFSAF/yxqdlkaf-sdk", env["GOPRIVATE"])

    def test_missing_private_offline_input(self) -> None:
        for reason in (
            b"no such file or directory",
            b"the system cannot find the path specified",
            b"module lookup disabled by goproxy=off",
        ):
            with self.subTest(reason=reason):
                self.assertTrue(
                    release.private_access_failed(b"github.com/dadafsaf/yi: " + reason)
                )
                self.assertFalse(
                    release.private_access_failed(b"public.example/module: " + reason)
                )

    def test_failure_before_publication(self) -> None:
        for diagnostic, code, calls in [
            (
                b"github.com/DADAFSAF/yi: 404 Not Found\ni/o timeout",
                "release_private_module_access_failed",
                1,
            ),
            (
                b"github.com/DADAFSAF/yxqdlkaf-sdk/mcp-sdk/go: 403 Forbidden",
                "release_private_module_access_failed",
                1,
            ),
            (
                b"go: downloading github.com/DADAFSAF/yi\npublic: 404 Not Found",
                "release_dependency_resolution_failed",
                1,
            ),
            (b"i/o timeout", "release_dependency_timeout", 2),
            (
                b"github.com/DADAFSAF/yi authentication failed: secret",
                "release_private_module_access_failed",
                1,
            ),
            (b"checksum mismatch", "release_dependency_resolution_failed", 1),
        ]:
            fail = subprocess.CompletedProcess(["go"], 1, stderr=diagnostic)
            with (
                self.subTest(code=code),
                tempfile.TemporaryDirectory() as tmp,
                patch.object(release, "ROOT", Path(tmp)),
                patch.object(release, "git", side_effect=["", "a" * 40]),
                patch.object(release.shutil, "which", return_value="go"),
                patch.object(release.subprocess, "run", return_value=fail) as run,
            ):
                with self.assertRaisesRegex(RuntimeError, "^" + code + "$"):
                    release.build("amd64")
                self.assertEqual(run.call_count, calls)
                self.assertEqual(list((Path(tmp) / "artifacts/release").iterdir()), [])


class ReleaseTest(unittest.TestCase):
    def setUp(self) -> None:
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        self.enterContext(patch.object(release, "ROOT", root))
        self.enterContext(patch.dict(os.environ, {"INFRA_RELEASE_PROJECT_ID": "water"}))
        self.enterContext(
            patch.object(
                release,
                "git",
                side_effect=lambda op, *_: "a" * 40 if op == "rev-parse" else "",
            )
        )
        self.enterContext(patch.object(release.shutil, "which", return_value="go"))
        self.enterContext(
            patch.object(release, "prepare_dependencies", return_value={})
        )
        self.compiler = self.enterContext(
            patch.object(release.subprocess, "run", side_effect=self.compile)
        )
        self.target = (
            root / "artifacts" / "release" / ("water-" + "a" * 40 + "-linux-amd64")
        )
        self.target.parent.mkdir(parents=True)
        self.manifest = self.target.with_suffix(".json")

    @staticmethod
    def compile(args: list[str], **_: object) -> None:
        Path(args[args.index("-o") + 1]).write_bytes(b"app")

    def test_recover_after_binary_published(self) -> None:
        self.target.write_bytes(b"app")
        self.assertEqual(release.build("amd64"), self.target)
        self.assertEqual(
            json.loads(self.manifest.read_bytes())["sha256"],
            hashlib.sha256(b"app").hexdigest(),
        )
        self.assertEqual(release.build("amd64"), self.target)
        self.assertEqual(self.compiler.call_count, 1)

    def test_reject_different_orphan(self) -> None:
        self.target.write_bytes(b"unrelated")
        with self.assertRaises(ValueError):
            release.build("amd64")
        self.assertEqual(self.target.read_bytes(), b"unrelated")
        self.assertFalse(self.manifest.exists())

    def test_reject_wrong_target_metadata(self) -> None:
        release.build("amd64")
        manifest = json.loads(self.manifest.read_bytes())
        manifest["target"]["architecture"] = "aarch64"
        self.manifest.write_text(json.dumps(manifest), encoding="utf-8")
        with self.assertRaises(ValueError):
            release.build("amd64")

    def test_interrupted_before_manifest_then_retry(self) -> None:
        link = release.publish_once

        def interrupt(source: Path, target: Path) -> None:
            if target == self.manifest:
                raise InterruptedError
            link(source, target)

        with (
            patch.object(release, "publish_once", side_effect=interrupt),
            self.assertRaises(InterruptedError),
        ):
            release.build("amd64")
        self.assertTrue(self.target.exists())
        self.assertFalse(self.manifest.exists())
        self.assertEqual(release.build("amd64"), self.target)
        self.assertTrue(self.manifest.exists())

    def test_missing_binary_requires_matching_manifest(self) -> None:
        release.build("amd64")
        self.target.unlink()
        self.assertEqual(release.build("amd64"), self.target)
        self.assertEqual(self.target.read_bytes(), b"app")

    def test_reject_ambiguous_or_invalid_manifest(self) -> None:
        release.build("amd64")
        fields = json.loads(self.manifest.read_bytes())
        timestamp = fields.pop("built_at")
        valid = json.dumps({**fields, "built_at": timestamp})
        cases = [
            valid.replace('"project":', '"project":"wrong","project":'),
            valid.replace('"linkage":', r'"lin\u006bage":"wrong","linkage":'),
            valid.replace('"project":', '"Project":'),
            valid.replace('"built_at":', '"extra":0,"built_at":'),
            json.dumps(fields),
            valid[:-2],
            *(
                valid.replace(timestamp, bad)
                for bad in (
                    "2026-02-30T00:00:00Z",
                    "2026-01-01T00:00:00",
                    "2026-01-01T00:00:00+24:00",
                    "2026-01-01T00:00:00+00:60",
                )
            ),
        ]
        for raw in cases:
            with self.subTest(raw=raw):
                self.manifest.write_bytes(raw.encode())
                with self.assertRaisesRegex(ValueError, "existing_release_invalid"):
                    release.build("amd64")
                self.assertEqual(self.manifest.read_bytes(), raw.encode())
        self.target.unlink()
        with self.assertRaisesRegex(ValueError, "existing_release_invalid"):
            release.build("amd64")
        self.assertFalse(self.target.exists())

    def test_invalid_source_never_publishes(self) -> None:
        for checks, reason in (
            (["dirty"], "release_requires_clean_source"),
            (["", "short"], "release_revision_invalid"),
            (["", "a" * 40, "b" * 40], "release_source_changed"),
            (["", "a" * 40, "a" * 40, "dirty"], "release_source_changed"),
        ):
            with (
                self.subTest(checks=checks),
                patch.object(release, "git", side_effect=checks),
                self.assertRaisesRegex(ValueError, reason),
            ):
                release.build("amd64")
            self.assertEqual(list(self.target.parent.iterdir()), [])

    def test_cache_hit_rechecks_source(self) -> None:
        release.build("amd64")
        with (
            patch.object(release, "git", side_effect=["", "a" * 40, "b" * 40]),
            self.assertRaisesRegex(ValueError, "release_source_changed"),
        ):
            release.build("amd64")
        self.assertEqual(self.compiler.call_count, 1)

    def test_concurrent_conflict_preserves_winner(self) -> None:
        barrier = threading.Barrier(2, timeout=5)

        def parallel(args: list[str], **_: object) -> None:
            payload = bytes([barrier.wait()])
            Path(args[args.index("-o") + 1]).write_bytes(payload)

        self.compiler.side_effect = parallel
        with ThreadPoolExecutor(max_workers=2) as pool:
            attempts = [pool.submit(release.build, "amd64") for _ in range(2)]
            errors = [future.exception(timeout=10) for future in attempts]
        self.assertEqual(errors.count(None), 1)
        self.assertEqual([str(e) for e in errors if e], ["existing_release_invalid"])
        self.assertEqual(
            json.loads(self.manifest.read_bytes())["sha256"],
            hashlib.sha256(self.target.read_bytes()).hexdigest(),
        )

    def test_concurrent_publish(self) -> None:
        barrier = threading.Barrier(2, timeout=5)

        def parallel(args: list[str], **_: object) -> None:
            self.compile(args)
            barrier.wait()

        self.compiler.side_effect = parallel
        with ThreadPoolExecutor(max_workers=2) as pool:
            self.assertEqual(
                list(pool.map(release.build, ["amd64"] * 2)), [self.target] * 2
            )
        self.assertEqual(self.target.read_bytes(), b"app")
        self.assertEqual(
            json.loads(self.manifest.read_bytes())["sha256"],
            hashlib.sha256(b"app").hexdigest(),
        )


if __name__ == "__main__":
    unittest.main()
