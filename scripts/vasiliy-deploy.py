#!/usr/bin/env python3
"""Consent-gated Vasiliy delivery: signed firmware or a pretested voice/FX pair."""
import argparse
import os
import platform
import shlex
import shutil
import subprocess
import sys
from pathlib import Path

sys.dont_write_bytecode = True  # Offline plan does not even create a repo pyc.
from vasiliy_deploy_infinix import ENDPOINT, MAX_BACKEND, Refuse, backend_elf, describe, sha, version, hex64

SCRIPTS = Path(__file__).resolve().parent
SSH = ["ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
       "-o", "UpdateHostKeys=no", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10",
       "-o", "ServerAliveCountMax=3", "-o", "ClearAllForwardings=yes", "infinix"]


def main():
    p = argparse.ArgumentParser(description=__doc__, epilog=(
        "Source ESP-IDF before build/check/publish. Plan uses read-only pinned SSH unless "
        "--offline. Publish needs an independently pretested running OTA-v2 voice/gate pair, "
        "an operator-confirmed quiet window, and the exact approved signed image digest. "
        "Do not repeat publish after an interruption: inspect plan first. The tool does not send arbitrary reboot commands."))
    sub = p.add_subparsers(dest="mode", required=True)
    for mode in ("build", "check", "plan", "publish"):
        cmd = sub.add_parser(mode)
        cmd.add_argument("base", type=Path, help="directory of the installed signed build")
        if mode == "build":
            cmd.add_argument("version", type=version)
        else:
            cmd.add_argument("candidate", type=Path, help="directory of the signed candidate build")
        if mode in ("plan", "publish"):
            cmd.add_argument("--voice-sha256", type=hex64, required=mode == "publish",
                             help="exact SHA-256 of the pretested, running OTA-v2 voice executable")
            cmd.add_argument("--gate-sha256", type=hex64, required=mode == "publish",
                             help="exact SHA-256 of the pretested, running OTA-v2 gate executable")
        if mode == "plan":
            cmd.add_argument("--offline", action="store_true", help="inspect local metadata only; no SSH")
        if mode == "publish":
            cmd.add_argument("--approve-sha256", type=hex64, required=True)
            cmd.add_argument("--confirm-quiet", required=True, action="store_true",
                             help="operator has ensured no one will start a session during arming")
            cmd.add_argument("--manual-reboot", action="store_true",
                             help="required on 2.6.30: operator must physically reboot after ready, before cutoff")
    sub.add_parser("status", help="read board, OTA, service and executable status; no writes")
    check_backend = sub.add_parser("backend-plan", help="read running Infinix voice and gate digests, no uploads or writes")
    check_backend.add_argument("--gate-only", action="store_true", help="plan a gate-only switch without touching a completed OTA in the bridge")
    backend = sub.add_parser("backend", help="switch only changed Android binaries, using pins for both; never arms OTA")
    backend.add_argument("voice", type=Path)
    backend.add_argument("gate", type=Path)
    backend.add_argument("--current-voice-sha256", required=True, type=hex64)
    backend.add_argument("--current-gate-sha256", required=True, type=hex64)
    backend.add_argument("--approve-voice-sha256", required=True, type=hex64)
    backend.add_argument("--approve-gate-sha256", required=True, type=hex64)
    backend.add_argument("--confirm-quiet", required=True, action="store_true")
    args = p.parse_args()
    if args.mode == "status":
        return send_worker(["status"], timeout=60)
    if args.mode == "backend-plan":
        return send_worker(["backend-plan", *(["--gate-only"] if args.gate_only else [])], timeout=90)
    if args.mode == "backend":
        pins = (args.current_voice_sha256, args.current_gate_sha256,
                args.approve_voice_sha256, args.approve_gate_sha256)
        blobs = []
        for path in (args.voice, args.gate):
            with path.open("rb") as f:
                blobs.append(f.read(MAX_BACKEND + 1))
        if tuple(map(backend_elf, blobs)) != pins[2:]:
            raise Refuse("Candidate executables do not match approved SHA-256 pins")
        return send_worker(["backend-apply", *pins, *(str(len(b)) for b in blobs)],
                           data=b"".join(blobs), timeout=220)
    base = args.base.resolve(strict=True)
    target = args.candidate.resolve(strict=True) if args.mode != "build" else args.version
    signed = ["bash", str(SCRIPTS / "vasiliy-ota.sh")]
    # The bridge's Opus bindings are CGO-only. Do not inherit Android settings
    # from a prior cross-build into WSL host tests.
    arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
    host_env = dict(os.environ, GOOS="linux", CGO_ENABLED="1")
    if arch:
        host_env["GOARCH"] = arch
    if args.mode in ("build", "check"):
        return subprocess.run(signed + [args.mode, str(base), str(target)], env=host_env).returncode

    base_image = describe((base / "xiaozhi.bin").read_bytes())
    data = (target / "xiaozhi.bin").read_bytes()
    image = describe(data)
    if tuple(map(int, image.version.split('.'))) <= tuple(map(int, base_image.version.split('.'))):
        raise Refuse("Candidate version must increase")
    print(f"{args.mode}: {base_image.version} (ELF {base_image.elf}) -> {image.version} "
          f"(ELF {image.elf}); SHA256 {image.digest}; {len(data)} bytes; {ENDPOINT}", flush=True)
    if base_image.version == "2.6.30":
        print("2.6.30 needs a manual board reboot after ready; the legacy trigger is never used.", flush=True)
    if args.mode == "publish":
        if not args.confirm_quiet or args.approve_sha256 != image.digest:
            raise Refuse("Exact signed candidate digest and quiet-window confirmation required")
        if base_image.version == "2.6.30" and not args.manual_reboot:
            raise Refuse("2.6.30 migration requires --manual-reboot")
        subprocess.run(signed + ["check", str(base), str(target)], env=host_env, check=True)
        # The release filter in vasiliy-ota.sh does not cover the full FX gate suite.
        subprocess.run([shutil.which("go") or "/usr/local/go/bin/go", "test", "-race", "-count=1", "-timeout", "3m", "./cmd/fxvoice"],
                       cwd=SCRIPTS.parent / "server/voice", env=host_env, check=True)
        if (sha((base / "xiaozhi.bin").read_bytes()) != base_image.digest or
                sha((target / "xiaozhi.bin").read_bytes()) != image.digest):
            raise Refuse("Image changed during checks")
    else:
        print("Read-only plan: descriptor/digest only; run check for signed validation.", flush=True)
        if args.offline:
            return 0

    # The worker is an argument to python3 -c, not a file on the phone.
    # Only an authorized publish sends bytes on stdin. The remote digest check
    # occurs before any staging/arming. Quote even validated arguments for SSH.
    return send_worker([args.mode, *base_image, *image, args.voice_sha256 or "-", args.gate_sha256 or "-"],
                       data=data if args.mode == "publish" else b"", timeout=1320 if args.mode == "publish" else 90)


def send_worker(args, *, data=b"", timeout):
    worker = (SCRIPTS / "vasiliy_deploy_infinix.py").read_text()
    remote = shlex.join(["python3", "-I", "-B", "-c", worker, *args])
    return subprocess.run(SSH + [remote], input=data, timeout=timeout).returncode


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (Refuse, OSError, subprocess.SubprocessError) as e:
        print(f"vasiliy-deploy: {e}" if not isinstance(e, subprocess.TimeoutExpired) else
              "vasiliy-deploy: timed out; inspect read-only plan before doing anything else", file=sys.stderr)
        raise SystemExit(1)
    except KeyboardInterrupt:
        print("vasiliy-deploy: interrupted; inspect read-only plan before retrying", file=sys.stderr)
        raise SystemExit(130)
