#!/usr/bin/env python3
"""Run an explicitly opted-in SOOP Grid acceptance against an isolated Core."""
import json
from datetime import datetime, timezone
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
SOURCE = HERE.parents[1]
TAG_COMMIT = "97b3e92c081fc5d140f5c867a1733abc79418925"


def run(args, cwd=None, env=None, capture=False):
    return subprocess.run(args, cwd=cwd, env=env, check=True, text=True,
                          stdout=subprocess.PIPE if capture else None).stdout


def main():
    if os.environ.get("IR_SOOP_CORE_ACCEPTANCE") != "1":
        sys.exit("Set IR_SOOP_CORE_ACCEPTANCE=1 to opt in to a public SOOP recording.")
    account = os.environ.get("IR_SOOP_ACCOUNT_ACCEPTANCE", "")
    if account not in ("", "1"):
        sys.exit("Set IR_SOOP_ACCOUNT_ACCEPTANCE=1 to opt in to account mode, or unset it.")
    expected = os.environ.get("IR_SOOP_EXPECTED_RESOLUTION", "")
    if expected and not re.fullmatch(r"[1-9][0-9]{1,4}x[1-9][0-9]{1,4}", expected):
        sys.exit("Use WIDTHxHEIGHT for IR_SOOP_EXPECTED_RESOLUTION, for example 2560x1440.")
    channel = os.environ.get("IR_SOOP_PUBLIC_CHANNEL", "")
    if not re.fullmatch(r"(?:[A-Za-z0-9_][A-Za-z0-9_.-]{0,24}|https://play\.sooplive\.(?:com|co\.kr)/[A-Za-z0-9_][A-Za-z0-9_.-]{0,24}(?:/[1-9][0-9]{0,9})?/?)", channel):
        sys.exit("Set IR_SOOP_PUBLIC_CHANNEL to an authorized public live channel.")
    if not os.environ.get("IR_CORE_ROOT"):
        sys.exit("Set IR_CORE_ROOT to a Core repository containing v0.2.6.")
    core = Path(os.environ["IR_CORE_ROOT"]).resolve()
    for tool in ("git", "tar", "go", "node", "npm", "ffmpeg", "ffprobe"):
        if not shutil.which(tool):
            sys.exit("Missing dependency: " + tool)
    env = dict(os.environ, GOWORK="off", GIT_NO_REPLACE_OBJECTS="1")
    if run(["git", "rev-parse", "refs/tags/v0.2.6^{commit}"], core, env, True).strip() != TAG_COMMIT:
        sys.exit("Unexpected Core v0.2.6 tag.")
    sdk = json.loads(run(["go", "list", "-m", "-json",
                          "github.com/integrated-recorder/adapter-sdk-go"], SOURCE, env, True))
    if sdk.get("Version") != "v0.5.0" or sdk.get("Replace"):
        sys.exit("SOOP must use the released Adapter SDK v0.5.0 without a replacement.")
    if env.get("IR_SOOP_AGE_CHANNEL"):
        if account != "1" or env["IR_SOOP_AGE_CHANNEL"] != channel:
            sys.exit("Use the same pinned show in account mode for the access comparison.")
        run(["go", "test", "-count=1", "-v", "-run", "^TestGridAnonymousGate$", "./internal/soop"], SOURCE, env)
    with tempfile.TemporaryDirectory(prefix="ir-soop-grid-") as tmp:
        temp = Path(tmp).resolve()
        # Match the release workflow. The checked-in static UI can predate
        # the tag's TypeScript source. Never overwrite the user's checkout.
        archive = temp / "core.tar"
        run(["git", "archive", "--format=tar", "-o", str(archive), TAG_COMMIT], core, env)
        core = temp / "core"
        core.mkdir()
        run(["tar", "-xf", str(archive)], core, env)
        env["IR_CORE_ROOT"] = str(core)
        run(["npm", "ci", "--prefer-offline", "--no-audit", "--no-fund"], core / "web", env)
        run(["npm", "run", "build"], core / "web", env)
        binary = temp / "integrated-recorder-adapter-soop"
        run(["go", "build", "-trimpath", "-buildvcs=false", "-o", str(binary),
             "./cmd/integrated-recorder-adapter-soop"], SOURCE, env)
        shutil.copyfile(HERE / "testdata/soop_grid_test.go",
                        core / "internal/runtimehost/bootstrap/soop_grid_acceptance_test.go")
        env.update(IR_SOOP_ADAPTER_BINARY=str(binary), IR_SOOP_BROWSER_SCRIPT=str(HERE / "browser.cjs"),
                   IR_SOOP_CORE_BUILD_TIME=datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"))
        run(["go", "test", "-buildvcs=false", "-p", "3",
             "./internal/runtimehost/bootstrap", "-run", "^TestSOOPGridAcceptance$",
             "-count=1", "-v", "-timeout", "35m" if account else "15m"], core, env)


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError:
        sys.exit("Acceptance command failed.")
