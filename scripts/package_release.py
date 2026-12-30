"""构建一次固定 Linux 静态二进制及统一清单，不操作目标主机。"""

import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from datetime import UTC, datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def git(*arguments: str) -> str:
    executable = shutil.which("git")
    if executable is None:
        raise ValueError("git_required")
    return subprocess.check_output(  # noqa: S603 -- fixed internal Git argv, no shell
        [executable, *arguments], cwd=ROOT, text=True
    ).strip()


def release_fields(
    project_id: str, revision: str, architecture: str, digest: str
) -> dict[str, object]:
    return {
        "schema_version": "release-manifest/1",
        "project": project_id,
        "deployment_type": "systemd_binary",
        "sources": {"water": revision},
        "target": {
            "os": "linux",
            "architecture": {"amd64": "x86_64", "arm64": "aarch64"}[architecture],
        },
        "runtime": {
            "linkage": "static",
            "entrypoint": "app",
            "data_changes": "none",
        },
        "sha256": digest,
    }


def unique_fields(pairs: list[tuple[str, object]]) -> dict[str, object]:
    fields = dict(pairs)
    if len(fields) != len(pairs):
        raise ValueError("existing_release_invalid")
    return fields


def verify_manifest(path: Path, expected: dict[str, object]) -> None:
    try:
        manifest = json.loads(
            path.read_text(encoding="utf-8"), object_pairs_hook=unique_fields
        )
        timestamp = (
            manifest.pop("built_at", None) if isinstance(manifest, dict) else None
        )
        if (
            manifest != expected
            or not isinstance(timestamp, str)
            or not re.fullmatch(
                r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)",
                timestamp,
                re.ASCII,
            )
        ):
            raise ValueError("invalid release fields")
        datetime.fromisoformat(timestamp)
    except (ValueError, RecursionError) as exc:
        raise ValueError("existing_release_invalid") from exc


def verify_source(revision: str) -> None:
    if git("rev-parse", "HEAD") != revision or git("status", "--porcelain"):
        raise ValueError("release_source_changed")


def publish_once(source: Path, destination: Path) -> None:
    # The closed staged file lives on the same volume. Never overwrite
    # another publisher's result. The caller verifies the winning file.
    try:
        os.link(source, destination)
    except FileExistsError:
        pass


def progress(stage: str, started: float) -> None:
    elapsed = time.monotonic() - started
    print(f"water release: {stage} elapsed={elapsed:.2f}s", file=sys.stderr, flush=True)


def private_access_failed(diagnostic: bytes) -> bool:
    reasons = (
        b"authentication failed",
        b"could not read username",
        b"repository not found",
        b"404 not found",
        b"403 forbidden",
        b"401 unauthorized",
        b"410 gone",
        b"disabled by govcs",
        b"no such file or directory",
        b"the system cannot find the path specified",
        b"the system cannot find the file specified",
        b"module lookup disabled by goproxy=off",
    )
    return any(
        b"github.com/dadafsaf/" in line and any(reason in line for reason in reasons)
        for line in diagnostic.splitlines()
    )


def prepare_dependencies(executable: str, architecture: str) -> dict[str, str]:
    """Resolve only the target's imports before building in offline mode."""
    private = "github.com/DADAFSAF/yi,github.com/DADAFSAF/yxqdlkaf-sdk"
    env = dict(
        os.environ,
        GOOS="linux",
        GOARCH=architecture,
        CGO_ENABLED="0",
        GOWORK="off",
        GIT_TERMINAL_PROMPT="0",
    )
    inherited = env.get("GOPRIVATE", "")
    for key in ("GOPRIVATE", "GONOSUMDB", "GONOPROXY"):
        # Infra's trusted module proxy serves private imports without Git fallback.
        if key == "GONOPROXY" and env.get(key) == "none":
            continue
        prefixes = (env.get(key) or inherited).split(",") + private.split(",")
        env[key] = ",".join(dict.fromkeys(filter(None, prefixes)))
    command = [executable, "list", "-mod=readonly", "-deps", "./cmd/waterd"]
    started = time.monotonic()
    for attempt in range(2):
        progress(f"dependencies attempt={attempt + 1}", started)
        try:
            result = subprocess.run(  # noqa: S603
                command,
                cwd=ROOT,
                env=env,
                timeout=90,
                check=False,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.PIPE,
            )
        except subprocess.TimeoutExpired:
            if attempt:
                raise RuntimeError("release_dependency_timeout") from None
            continue
        if not result.returncode:
            progress("dependencies_resolved", started)
            return dict(env, GOPROXY="off", GONOPROXY="none")
        diagnostic = result.stderr.lower()
        if private_access_failed(diagnostic):
            raise RuntimeError("release_private_module_access_failed")
        if b"timeout" in diagnostic or b"deadline exceeded" in diagnostic:
            if attempt == 0:
                continue
            raise RuntimeError("release_dependency_timeout")
        raise RuntimeError("release_dependency_resolution_failed")
    raise RuntimeError("release_dependency_timeout")


def build(architecture: str) -> Path:
    if architecture not in {"amd64", "arm64"}:
        raise ValueError("release_architecture_invalid")
    started = time.monotonic()
    project_id = os.environ.get("INFRA_RELEASE_PROJECT_ID", "water")
    if not re.fullmatch(r"[a-z][a-z0-9-]{0,31}", project_id):
        raise ValueError("release_project_id_invalid")
    executable = shutil.which("go")
    if executable is None:
        raise ValueError("go_toolchain_required")
    if git("status", "--porcelain"):
        raise ValueError("release_requires_clean_source")
    revision = git("rev-parse", "HEAD")
    if not re.fullmatch(r"[0-9a-f]{40}", revision):
        raise ValueError("release_revision_invalid")
    output = ROOT / "artifacts" / "release"
    output.mkdir(parents=True, exist_ok=True)
    target = output / f"water-{revision}-linux-{architecture}"
    manifest_path = target.with_suffix(".json")
    if target.exists() and manifest_path.exists():
        digest = hashlib.sha256(target.read_bytes()).hexdigest()
        verify_manifest(
            manifest_path, release_fields(project_id, revision, architecture, digest)
        )
        verify_source(revision)
        progress("artifact_reused", started)
        return target
    build_env = prepare_dependencies(executable, architecture)
    with tempfile.TemporaryDirectory(dir=output) as temporary:
        compile_started = time.monotonic()
        progress("compile", started)
        binary = Path(temporary) / "app"
        subprocess.run(  # noqa: S603 -- fixed Go build argv and declared target, no shell
            [
                executable,
                "build",
                "-mod=readonly",
                "-trimpath",
                "-buildvcs=true",
                "-o",
                str(binary),
                "./cmd/waterd",
            ],
            cwd=ROOT,
            check=True,
            env=build_env,
            stdin=subprocess.DEVNULL,
        )
        progress("compiled", compile_started)
        verify_source(revision)
        digest = hashlib.sha256(binary.read_bytes()).hexdigest()
        fields = release_fields(project_id, revision, architecture, digest)
        if manifest_path.exists():
            verify_manifest(manifest_path, fields)
        manifest = {**fields, "built_at": datetime.now(UTC).isoformat()}
        pending = Path(temporary) / "manifest.json"
        pending.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
        publish_once(binary, target)
        if hashlib.sha256(target.read_bytes()).hexdigest() != digest:
            raise ValueError("existing_release_invalid")
        publish_once(pending, manifest_path)
        verify_manifest(manifest_path, fields)
    progress("artifact_verified", started)
    return target


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=("amd64", "arm64"), default="amd64")
    print(build(parser.parse_args().arch))
