"""Private worker for vasiliy-deploy.py; transmitted in-memory via pinned SSH."""
import argparse
import ctypes
import datetime as dt
import fcntl
import hashlib
import json
import os
import re
import shlex
import signal
import stat
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path
from typing import NamedTuple

FX = "vasiliy-awak3r.fxtun.ru"
ENDPOINT = f"wss://{FX}/voice/ws"
LOCAL = "http://127.0.0.1:8792"
GATE = "http://127.0.0.1:18796"
PUBLIC = f"https://{FX}"
VOICE = "vasiliy-voice"
SIBLINGS = ("vasiliy-robot", "vasiliy-models", "vasiliy-fx-gate", "vasiliy-fx-link")
VERSION = r"(?:0|[1-9][0-9]{0,3})(?:\.(?:0|[1-9][0-9]{0,3})){2}"
HEX = r"[a-f0-9]{64}"
MAX_IMAGE = 0x3f0000
MAX_LOG = 262144
WINDOW = dt.timedelta(minutes=20)
MARGIN = dt.timedelta(minutes=6)
IDLE = {"empty", "sent", "failed", "expired", "cancelled"}
PHASES = {"inactive", "armed", "cutoff", "offered", "boot_confirmed", "expired"}
LEGACY_2630 = "f1f7826c188de14ef76914329b1b316f8e0df68bc6d73b06cb9f7215993f8817"
BOOT = re.compile(rf"OTA: boot reported version=({VERSION}) ELF matched(?: sha256=({HEX}))?")


class Refuse(Exception):
    pass


class Image(NamedTuple):
    version: str
    elf: str
    digest: str


def version(s):
    if not re.fullmatch(VERSION, s):
        raise argparse.ArgumentTypeError("expected canonical X.Y.Z")
    return s


def hex64(s):
    if not re.fullmatch(HEX, s):
        raise argparse.ArgumentTypeError("expected 64 lowercase hex characters")
    return s


def sha(data):
    return hashlib.sha256(data).hexdigest()


def describe(data):
    if (not 8192 <= len(data) <= MAX_IMAGE or data[0] != 0xe9 or
            data[12:14] != b"\x09\x00" or data[32:36] != b"\x32\x54\xcd\xab" or
            not data[80:112].startswith(b"xiaozhi\x00") or b"quandong-s3-dev\x00" not in data):
        raise Refuse("Not a Quandong ESP32-S3 OTA app image")
    v = data[48:80].rstrip(b"\0").decode("ascii", errors="replace")
    elf = data[176:208]
    if not re.fullmatch(VERSION, v) or not any(elf):
        raise Refuse("Invalid OTA descriptor")
    return Image(v, elf.hex(), sha(data))


def now():
    return dt.datetime.now(dt.timezone.utc)


def utc(when):
    return when.isoformat(timespec="seconds").replace("+00:00", "Z")


def say(message):
    # Losing SSH output is not itself a reason to interrupt cleanup/watch.
    try:
        print(message, flush=True)
    except BrokenPipeError:
        pass


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


class Site:
    def __init__(self):
        if self.command("getprop", "ro.product.model") != "Infinix X676B":
            raise Refuse("Wrong phone model")
        self.root = Path.home() / "projects/vasiliy"
        self.panel = self.root / "panel"
        self.ota = self.root / "releases/ota"
        self.window = self.panel / "ota-window.env"
        self.svdir = Path(os.environ["PREFIX"]) / "var/service"
        if os.getuid() == 0 or Path(os.environ["PREFIX"]) != Path("/data/data/com.termux/files/usr"):
            raise Refuse("Expected an unprivileged Termux shell")
        self.http = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
        for path in (self.panel, self.ota):
            info = path.lstat()
            if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
                raise Refuse("OTA and panel directories must be private Termux directories")
        launcher = self.svdir / VOICE / "run"
        text = launcher.read_text()
        if (launcher.resolve() != (self.root / "current/infinix/run").resolve() or
                'source "$v/panel/ota-window.env"' not in text or
                f'-endpoint {ENDPOINT}' not in text):
            raise Refuse("Unexpected runit voice launcher or FX endpoint")

    def command(self, *args):
        try:
            return subprocess.check_output(args, stderr=subprocess.DEVNULL, text=True, timeout=20,
                                           env=dict(os.environ, SVDIR=str(getattr(self, "svdir", "")))).strip()
        except (OSError, subprocess.SubprocessError):
            raise Refuse(f"Command failed: {args[0]} {args[1]}") from None

    def pid(self, role):
        s = self.command("sv", "status", str(self.svdir / role))
        m = re.match(r"run: [^\n]+?: \(pid ([1-9][0-9]*)\)", s)
        if not m:
            raise Refuse(f"{role} not running under runit")
        return int(m[1])

    def restart(self):
        self.restart_role(VOICE)

    def restart_role(self, role):
        self.command("sv", "-w", "15", "restart", str(self.svdir / role))

    def proc(self, pid):
        return Path(f"/proc/{pid}")

    def binary(self, pid, path):
        exe = self.proc(pid) / "exe"
        if exe.readlink() != path.resolve(strict=True):
            raise Refuse(f"Unexpected running executable for {path.name}")
        data = exe.read_bytes()
        if sha(data) != sha(path.read_bytes()):
            raise Refuse(f"Running executable differs from installed {path.name}")
        return data

    def voice_env(self, pid):
        raw = (self.proc(pid) / "environ").read_bytes().split(b"\0")
        args = (self.proc(pid) / "cmdline").read_bytes().split(b"\0")
        if not any(a in (b"-endpoint", b"--endpoint") and b == ENDPOINT.encode()
                   for a, b in zip(args, args[1:])):
            raise Refuse("Running voice is not configured for the pinned FX endpoint")
        return dict(pair.decode("ascii").split("=", 1) for pair in raw if pair.startswith(b"VOICE_OTA_") and b"=" in pair)

    def probe(self, url, *, token=None, expected=200, method="GET", absent_ok=False):
        req = urllib.request.Request(url, method=method, data=b"" if method == "POST" else None,
                                     headers={"Authorization": f"Bearer {token}"} if token else {})
        try:
            with self.http.open(req, timeout=4) as resp:
                code, body = resp.status, resp.read(4097)
        except urllib.error.HTTPError as e:
            code, body = e.code, b""
            e.close()
        except OSError:
            raise Refuse(f"Unavailable: {url}") from None
        if code == 404 and absent_ok:
            return None
        if code != expected or len(body) > 4096:
            raise Refuse(f"Unexpected response for {url}: HTTP {code}")
        return body

    def health(self):
        if self.probe(LOCAL + "/voice/healthz") != b"ok\n":
            raise Refuse("Unexpected voice health body")
        for origin in (GATE, PUBLIC):
            self.probe(origin + "/voice/ws", expected=401)
            # Unauthenticated bootstrap never gets to the board or takes an offer.
            self.probe(origin + "/voice/bootstrap", method="POST", expected=401)

    def status(self, name, key_name=None):
        token = None
        if key_name:
            token = (self.panel / f"{key_name}.key").read_text().strip()
            if not re.fullmatch(HEX, token):
                raise Refuse(f"Missing valid key for {name} status")
        raw = self.probe(LOCAL + f"/internal/{name}", token=token, absent_ok=key_name is None)
        if raw is None:
            return None
        try:
            value = json.loads(raw)
        except (ValueError, UnicodeError):
            raise Refuse(f"Invalid {name} status") from None
        if not isinstance(value, dict):
            raise Refuse(f"Invalid {name} status")
        return value

    def ota_status(self):
        result = self.status("ota-status")
        if result is None:
            return None  # Read-only diagnostics of old production bridge.
        if (not isinstance(result.get("phase"), str) or result["phase"] not in PHASES or
                not isinstance(result.get("voice_active"), bool) or
                not isinstance(result.get("intercom_state"), str) or
                any(type(result.get(key)) is not int or result[key] < 0 for key in ("trigger_attempts", "trigger_acks"))):
            raise Refuse("Unexpected OTA status schema")
        return result

    def board(self, expected, since=None, idle=True):
        board = self.status("board", "telemetry")
        try:
            seen = dt.datetime.fromisoformat(board["last_seen"].replace("Z", "+00:00"))
            age = now() - seen
        except (KeyError, ValueError, TypeError, AttributeError):
            raise Refuse("No authenticated timestamped board telemetry") from None
        if (board.get("firmware") != expected or not isinstance(board.get("connected"), bool) or
                not dt.timedelta(seconds=-5) <= age <= dt.timedelta(minutes=15) or
                (since and seen < since)):
            raise Refuse(f"Board telemetry does not freshly corroborate firmware {expected}")
        if idle and board["connected"]:
            raise Refuse("Board conversation/intercom socket is active")
        return board, seen

    def idle(self, expected):
        _, seen = self.board(expected)
        ota = self.ota_status()
        if ota and ota["voice_active"]:
            raise Refuse("Voice session slot is active")
        state = self.status("intercom", "intercom").get("state")
        if state not in IDLE or (ota and ota["intercom_state"] not in IDLE):
            raise Refuse("Intercom is queued/sending or state is unknown")
        return seen

    def live_log(self, pid):
        log = self.root / "log/vasiliy-voice.log"
        fd = self.proc(pid) / "fd/1"
        name = str(fd.readlink()).removesuffix(" (deleted)")
        if name not in (str(log), str(log) + ".1") or not stat.S_ISREG(fd.stat().st_mode):
            raise Refuse("Voice stdout does not point to the expected regular log")
        return fd

    def verify_base(self, pid, base, env, status):
        # Read the active log via its fd; rotation/unlink does not change it.
        previous = self.root / "log/vasiliy-voice.log.1"
        current = self.live_log(pid)
        newer = tail(current)
        older = tail(previous) if previous.is_file() and not current.samefile(previous) else []
        markers = [m for line in older + newer if (m := BOOT.fullmatch(message(line)))]
        if not markers:
            raise Refuse("No authenticated boot marker in bounded voice logs")
        v, elf = markers[-1].groups()
        if v != base.version or (elf and elf != base.elf):
            raise Refuse("Latest authenticated boot version/ELF does not match the base")
        if elf:
            return "exact authenticated version/ELF log"
        # The single migration was independently reconciled against this
        # version's production archive. Never generalize the legacy marker
        # (which does not print the ELF) to arbitrary version/digest pairs.
        pinned_legacy = (base.version, base.digest) == ("2.6.30", LEGACY_2630)
        if not pinned_legacy and not (status and status["phase"] == "boot_confirmed" and
                                     status.get("to") == base.version and env.get("VOICE_OTA_SHA256") == base.digest):
            raise Refuse("Boot log has no full ELF and no matching digest-bound boot_confirmed process")
        path = self.ota / base.digest
        if not private_regular(path) or describe(path.read_bytes()) != base:
            raise Refuse("Active base differs from the private archived release")
        return ("pinned 2.6.30 migration" if pinned_legacy else "digest-bound boot_confirmed process") + \
            ": authenticated ELF-matched log + byte-identical archived release"


def private_regular(path):
    st = path.lstat()
    return stat.S_ISREG(st.st_mode) and st.st_uid == os.getuid() and stat.S_IMODE(st.st_mode) == 0o600


def tail(path, start=0):
    with path.open("rb") as f:
        end = f.seek(0, os.SEEK_END)
        if end < start:
            raise Refuse("Voice log was truncated during watch")
        pos = max(start, end - MAX_LOG)
        f.seek(pos)
        data = f.read(MAX_LOG)
    if pos > start:
        data = data.partition(b"\n")[2]
    return data.decode("utf-8", errors="replace").splitlines()


def message(line):
    # Only precisely formatted Go logger entries, never substring-match speech or URLs.
    m = re.fullmatch(r"\d{4}/\d\d/\d\d \d\d:\d\d:\d\d(?:\.\d+)? (.*)", line)
    return m[1] if m else ""


def preflight(site, base, voice_pin, gate_pin):
    vs = site.pid(VOICE)
    others = {s: site.pid(s) for s in SIBLINGS}
    voice = site.binary(vs, site.root / "current/voice")
    gate = site.binary(others["vasiliy-fx-gate"], site.root / "fx/fxvoice")
    site.binary(others["vasiliy-robot"], site.root / "current/robot")
    pins = (sha(voice), sha(gate))
    say(f"Running voice SHA256 {pins[0]}; FX gate SHA256 {pins[1]}")
    if os.path.lexists(site.window):
        raise Refuse("OTA env file already exists; inspect separately, do not overwrite")
    env = site.voice_env(vs)
    verify_disarmed(site, base, env)
    site.health()
    status = site.ota_status()
    proof = site.verify_base(vs, base, env, status)
    seen = site.idle(base.version)
    say(f"Base {base.version}: {proof}; board idle, last contact {utc(seen)}")
    if b"empty-ota2" not in voice or status is None:
        raise Refuse("Running voice lacks OTA-v2 marker/status; legacy arming is disabled")
    if any(supplied is not None and supplied != actual for supplied, actual in zip((voice_pin, gate_pin), pins)):
        raise Refuse("Running voice/gate do not match the pretested digests")
    return vs, others



def verify_disarmed(site, base, env):
    status = site.ota_status()
    if status is not None and status["phase"] not in ("inactive", "boot_confirmed"):
        raise Refuse(f"Running voice OTA phase is {status['phase']}; transfer may be in progress")
    if env:
        # Only the authenticated boot of this exact image is proof that this
        # board has finished transferring. Deadline alone is not that proof.
        if not (status and status["phase"] == "boot_confirmed" and status.get("to") == base.version and
                env.get("VOICE_OTA_SHA256") == base.digest):
            raise Refuse("Running voice still carries a previous OTA environment; reconcile separately")
    elif status and status["phase"] != "inactive":
        raise Refuse("OTA status does not match the supervised voice process")


def release_status(site, env, image):
    status = site.ota_status()
    if (not status or status.get("from") != env["VOICE_OTA_FROM"] or status.get("to") != image.version or
            status.get("deadline") != env["VOICE_OTA_UNTIL"]):
        raise Refuse("Live OTA status does not match the exact armed release")
    return status

def create_private(directory, content):
    with tempfile.NamedTemporaryFile(dir=directory, prefix=".ota-", delete=False) as f:
        path = Path(f.name)
        try:
            f.write(content)
            f.flush()
            os.fsync(f.fileno())
        except BaseException:
            path.unlink()
            raise
    return path


def rename_noreplace(source, dest):
    # Termux Python omits os.link; both paths are on the same filesystem.
    # RENAME_NOREPLACE keeps publication atomic without replacing a foreign file.
    try:
        rename = ctypes.CDLL(None, use_errno=True).renameat2
    except AttributeError:
        raise Refuse("Android libc lacks atomic renameat2; nothing published") from None
    rename.argtypes = (ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint)
    rename.restype = ctypes.c_int
    if rename(-100, os.fsencode(source), -100, os.fsencode(dest), 1) != 0:
        error = ctypes.get_errno()
        raise OSError(error, os.strerror(error), str(dest))


def stage(site, image, data):
    dest = site.ota / image.digest
    temp = create_private(site.ota, data)
    try:
        if sha(temp.read_bytes()) != image.digest:
            raise Refuse("Private staged image changed")
        try:
            rename_noreplace(temp, dest)
        except FileExistsError:
            pass  # Reuse only an identical private content-addressed file.
        if not private_regular(dest) or dest.read_bytes() != data:
            raise Refuse("Staged digest path already exists with different bytes or permissions")
        return dest
    finally:
        temp.unlink(missing_ok=True)


def remove_ours(path, expected_inode):
    if os.path.lexists(path):
        info = path.lstat()
        if (info.st_dev, info.st_ino) != expected_inode:
            raise Refuse("OTA env file changed externally; did not remove it")
        path.unlink()


def publish(site, base, image, pins, data):
    if describe(data) != image:
        raise Refuse("Upload does not match the authorized image")
    preflight(site, base, *pins)
    lockpath = site.panel / ".vasiliy-deploy.lock"
    with os.fdopen(os.open(lockpath, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600), "r+b") as lock:
        if not private_regular(lockpath):
            raise Refuse("Unexpected deployment lock ownership or mode")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise Refuse("Another deployment owns the OTA lock") from None
        prev, siblings = preflight(site, base, *pins)
        dest = stage(site, image, data)
        if site.pid(VOICE) != prev:
            raise Refuse("Voice process changed during staging")
        # Last possible observation; this is not a server-side maintenance lease.
        site.idle(base.version)
        armed_at = now().replace(microsecond=0)
        expiry = armed_at + WINDOW
        expiry_mono = time.monotonic() + (expiry - now()).total_seconds()
        env = {"VOICE_OTA_IMAGE": str(dest), "VOICE_OTA_SHA256": image.digest,
               "VOICE_OTA_FROM": base.version, "VOICE_OTA_SOURCE_ELF": base.elf,
               "VOICE_OTA_UNTIL": utc(expiry)}
        ready = f"OTA: ready {base.version} -> {image.version} until {utc(expiry)}"
        log = site.live_log(prev)
        old = log.stat()
        temp = create_private(site.panel, "".join(f"export {k}={shlex.quote(v)}\n" for k, v in env.items()).encode())
        record = temp.stat()
        inode = record.st_dev, record.st_ino
        restart_attempted = False
        try:
            if site.pid(VOICE) != prev:
                raise Refuse("Voice process changed before restart")
            previous_env = site.voice_env(prev)
            verify_disarmed(site, base, previous_env)
            site.verify_base(prev, base, previous_env, site.ota_status())
            site.idle(base.version)
            if site.pid(VOICE) != prev:
                raise Refuse("Voice process changed just before arming")
            # Atomic create without replacing somebody else's offer. Keep the
            # time between publication and the authorized restart minimal.
            rename_noreplace(temp, site.window)
            restart_attempted = True
            site.restart()
            pid, offset = wait_ready(site, prev, old, env, ready)
        except BaseException:
            if restart_attempted:
                say(f"Arming not verified. Do not restart or retry: the offer may exist until {utc(expiry)}.")
            raise
        finally:
            try:
                remove_ours(site.window, inode)
            finally:
                temp.unlink(missing_ok=True)
        cutoff = expiry - MARGIN
        local_cutoff = cutoff.astimezone().isoformat(timespec="seconds")
        try:
            release_status(site, env, image)
            check_live(site, pid, siblings, pins)
            say(f"Ready; env removed. Request cutoff {local_cutoff} ({utc(cutoff)}); expiry {utc(expiry)}.")
            if base.version == "2.6.30":
                say("Manually reboot the board now only if idle and before the request cutoff.")
            watch(site, pid, offset, expiry, expiry_mono, image, armed_at, siblings, pins, env)
        except BaseException:
            say(f"No automatic restart/disarm or rearm. Inspect plan; any loaded capability expires by {utc(expiry)} (phone UTC).")
            raise


def wait_ready(site, prev, old, env, ready):
    until = time.monotonic() + 15
    while time.monotonic() < until:
        pid = site.pid(VOICE)
        log = site.live_log(pid)
        info = log.stat()
        offset = old.st_size if (info.st_dev, info.st_ino) == (old.st_dev, old.st_ino) else 0
        if pid != prev and ready in map(message, tail(log, offset)) and site.voice_env(pid) == env:
            return pid, offset
        time.sleep(0.5)
    raise Refuse("No fresh release configuration/ready log after restart")


def check_live(site, pid, siblings, pins):
    if site.pid(VOICE) != pid or any(site.pid(role) != old for role, old in siblings.items()):
        raise Refuse("Voice or a sibling process changed unexpectedly")
    if (sha(site.binary(pid, site.root / "current/voice")) != pins[0] or
            sha(site.binary(siblings["vasiliy-fx-gate"], site.root / "fx/fxvoice")) != pins[1]):
        raise Refuse("Runtime voice/gate digest changed")
    site.health()


def watch(site, pid, offset, expiry, expiry_mono, image, armed_at, siblings, pins, env):
    offered = False
    last = offset
    boot_marker = False
    reported_attempts = (-1, -1)
    while time.monotonic() < expiry_mono and now() < expiry:
        if site.pid(VOICE) != pid:
            raise Refuse("Voice restarted during watch; env was removed; inspect state")
        state = release_status(site, env, image)
        counts = state["trigger_attempts"], state["trigger_acks"]
        if counts != reported_attempts and any(counts):
            say(f"Standby trigger: attempts={counts[0]}, acknowledgements={counts[1]} (not boot evidence).")
        reported_attempts = counts
        log = site.live_log(pid)
        with log.open("rb") as f:
            f.seek(last)
            block = f.read(MAX_LOG)
        complete, sep, _ = block.rpartition(b"\n")
        if not sep and len(block) == MAX_LOG:
            raise Refuse("Cannot follow bounded voice log")
        if sep:
            last += len(complete) + 1
        # Latch an exact post-restart matching-ELF event; do not treat an ack
        # or a completed HTTP transfer as a successful boot.
        for line in complete.decode("utf-8", errors="replace").splitlines():
            text = message(line)
            if not offered and text.startswith("OTA: offering ") and text.endswith(f" -> {image.version}"):
                offered = True
                say("Offer issued; do not restart or reset during a transfer.")
            match = BOOT.fullmatch(text)
            if match and match[1] == image.version and match[2] in (None, image.elf):
                boot_marker = True
        if boot_marker and state["phase"] == "boot_confirmed":
            site.board(image.version, since=armed_at, idle=False)
            check_live(site, pid, siblings, pins)
            say(f"Authenticated boot confirmed: {image.version}, exact target ELF matched; offer closed.")
            return
        time.sleep(1)
    if now() < expiry:
        raise Refuse("Watch clock diverged; expiry not verified")
    check_live(site, pid, siblings, pins)
    if release_status(site, env, image)["phase"] not in ("expired", "boot_confirmed"):
        raise Refuse("Watch expired but live closure is not verified")
    raise Refuse("OTA window expired without confirmed boot; new requests are closed by expiry; no restart attempted")


BACKEND_ROLES = (VOICE, "vasiliy-fx-gate")
MAX_BACKEND = 64 * 1024 * 1024


def backend_elf(data):
    if (not 64 <= len(data) <= MAX_BACKEND or
            data[:7] != b"\x7fELF\x02\x01\x01" or data[16:20] != b"\x03\0\xb7\0"):
        raise Refuse("Expected an ARM64 Android PIE executable")
    return sha(data)


def confirmed_expired_release(site, pid, env, status):
    # Expiry alone cannot prove that a transfer ended. Require the exact
    # archived image, the loaded transaction, and fresh authenticated boot.
    if not env or not status or status["phase"] != "boot_confirmed":
        return False
    digest = env.get("VOICE_OTA_SHA256", "")
    deadline = env.get("VOICE_OTA_UNTIL", "")
    if (not re.fullmatch(HEX, digest) or status.get("deadline") != deadline or
            status.get("from") != env.get("VOICE_OTA_FROM")):
        return False
    try:
        until = dt.datetime.fromisoformat(deadline.replace("Z", "+00:00"))
    except ValueError:
        return False
    if until.tzinfo is None or now() <= until:
        return False
    archive = site.ota / digest
    if str(archive) != env.get("VOICE_OTA_IMAGE") or not private_regular(archive):
        return False
    if not 8192 <= archive.stat().st_size <= MAX_IMAGE:
        return False
    image = describe(archive.read_bytes())
    if image.digest != digest or image.version != status.get("to"):
        return False
    if site.verify_base(pid, image, env, status) != "exact authenticated version/ELF log":
        return False
    site.idle(image.version)
    return True


def backend_preflight(site, old_pins=None, *, gate_only=False):
    paths = (site.root / "current/voice", site.root / "fx/fxvoice")
    live = {role: site.pid(role) for role in (VOICE, *SIBLINGS)}
    blobs = [site.binary(live[role], path) for role, path in zip(BACKEND_ROLES, paths)]
    pins = tuple(map(backend_elf, blobs))
    if old_pins is not None and old_pins != pins:
        raise Refuse("Running pair differs from the approved rollback pins")
    env = site.voice_env(live[VOICE])
    status = site.ota_status()
    # The running bridge retains its env after an exact authenticated target
    # boot. A gate-only swap can leave that closed transaction untouched.
    completed_gate_only = bool(gate_only and status and status["phase"] == "boot_confirmed")
    if os.path.lexists(site.window):
        raise Refuse("OTA config present in file; do not restart")
    finished = completed_gate_only or confirmed_expired_release(site, live[VOICE], env, status)
    if env and not finished:
        raise Refuse("OTA config present in process; do not restart")
    if status is not None and ((status["phase"] != "inactive" and not finished) or
                               status["voice_active"] or status["intercom_state"] not in IDLE):
        raise Refuse("OTA, voice session or intercom is active")
    if site.status("board", "telemetry").get("connected") is not False:
        raise Refuse("Board conversation is active or unknown")
    if site.status("intercom", "intercom").get("state") not in IDLE:
        raise Refuse("Intercom is active or unknown")
    site.health()
    return live, paths, blobs, pins


def deploy_backend(site, current_pins, candidate_pins, blobs):
    changes = [i for i, (old, new) in enumerate(zip(current_pins, candidate_pins)) if old != new]
    if tuple(map(backend_elf, blobs)) != candidate_pins or not changes:
        raise Refuse("Both executables must match their approved pins and at least one must change")
    gate_only = changes == [1]
    # Share the lock with firmware publication, never switch with an armed window.
    lockpath = site.panel / ".vasiliy-deploy.lock"
    with os.fdopen(os.open(lockpath, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600), "r+b") as lock:
        if not private_regular(lockpath):
            raise Refuse("Unexpected deployment lock ownership or mode")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise Refuse("Another deployment owns the lock") from None
        live, aliases, previous, _ = backend_preflight(site, current_pins, gate_only=gate_only)
        paths = tuple(p.resolve(strict=True) for p in aliases)
        if not all(p.is_relative_to(site.root) for p in paths):
            raise Refuse("Executable path escaped the Vasiliy tree")
        rollback = site.panel / "backend-rollback"
        rollback.mkdir(mode=0o700, exist_ok=True)
        info = rollback.lstat()
        if not stat.S_ISDIR(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
            raise Refuse("Rollback directory is not private")
        backup = Path(tempfile.mkdtemp(prefix="pair.", dir=rollback))
        stages, switched = {}, []
        try:
            for i in changes:
                path, old, new = paths[i], previous[i], blobs[i]
                saved = backup / BACKEND_ROLES[i]
                saved.write_bytes(old)
                saved.chmod(0o600)
                if sha(saved.read_bytes()) != current_pins[i]:
                    raise Refuse("Rollback copy verification failed")
                stage = create_private(path.parent, new)
                stages[i] = stage
                stage.chmod(stat.S_IMODE(path.stat().st_mode))
                if sha(stage.read_bytes()) != candidate_pins[i]:
                    raise Refuse("Staged binary verification failed")
            say(f"Rollback copies saved in {backup}")
            current, _, _, _ = backend_preflight(site, current_pins, gate_only=gate_only)
            if current != live or paths != tuple(p.resolve(strict=True) for p in aliases):
                raise Refuse("Services or executable paths changed during staging")
            for i in changes:
                role, path, stage = BACKEND_ROLES[i], paths[i], stages[i]
                if site.pid(role) != live[role] or sha(path.read_bytes()) != current_pins[i]:
                    raise Refuse("Target changed before install")
                os.replace(stage, path)
                switched.append(i)
                site.restart_role(role)
                pid = site.pid(role)
                if pid == live[role] or sha(site.binary(pid, path)) != candidate_pins[i]:
                    raise Refuse(f"New {role} process does not match the candidate")
            roles_changed = {BACKEND_ROLES[i] for i in changes}
            if any(site.pid(r) != live[r] for r in live if r not in roles_changed):
                raise Refuse("Unrelated service PID changed")
            site.health()
            status = site.ota_status()
            safe_phases = {"inactive", "boot_confirmed"} if gate_only else {"inactive"}
            if status is None or status["phase"] not in safe_phases:
                raise Refuse("Running bridge does not report the expected closed OTA state")
            say(f"Switched and verified: {', '.join(BACKEND_ROLES[i] for i in changes)}; no OTA window was opened.")
        except BaseException:
            failed = []
            for i in reversed(switched):
                role, path = BACKEND_ROLES[i], paths[i]
                restore = None
                try:
                    old = (backup / role).read_bytes()
                    if sha(old) != current_pins[i]:
                        raise Refuse("Rollback pin mismatch")
                    restore = create_private(path.parent, old)
                    restore.chmod(stat.S_IMODE(path.stat().st_mode))
                    os.replace(restore, path)
                    site.restart_role(role)
                    if sha(site.binary(site.pid(role), path)) != current_pins[i]:
                        raise Refuse("Rollback verification failed")
                except (Refuse, OSError):
                    failed.append(role)
                finally:
                    if restore is not None:
                        restore.unlink(missing_ok=True)
            if failed:
                raise Refuse(f"Rollback did not verify for {', '.join(failed)}; inspect {backup}") from None
            if switched:
                site.health()
                say("Prior voice/FX binaries restored and health verified.")
            raise
        finally:
            for stage in stages.values():
                stage.unlink(missing_ok=True)


def maintenance_snapshot(site):
    """Independent, read-only probes; a broken hop must not hide other results."""
    def available(fn):
        try:
            return fn()
        except (Refuse, OSError, ValueError, KeyError, TypeError):
            return None

    def board_status():
        raw = site.status("board", "telemetry")
        firmware = raw.get("firmware")
        firmware = firmware if isinstance(firmware, str) and re.fullmatch(VERSION, firmware) else None
        last_seen = raw.get("last_seen")
        seen = dt.datetime.fromisoformat(last_seen.replace("Z", "+00:00")) if isinstance(last_seen, str) else None
        age = (now() - seen).total_seconds() if seen and seen.tzinfo else None
        state = ("voice_session" if raw.get("connected") is True else
                 "unknown" if raw.get("connected") is not False else
                 "never_seen" if age is None else "unknown" if age < -5 else
                 "standby" if age <= 60 else "stale")
        return {"firmware": firmware, "last_seen": utc(seen) if seen and seen.tzinfo else None, "state": state}

    roles = (*BACKEND_ROLES, "vasiliy-fx-link", "vasiliy-robot", "vasiliy-models", "vasiliy-panel")
    pids = {r: available(lambda r=r: site.pid(r)) for r in roles}
    paths = (site.root / "current/voice", site.root / "fx/fxvoice")
    pins = {r: available(lambda r=r, p=p: sha(site.binary(pids[r], p))) if pids[r] else None
            for r, p in zip(BACKEND_ROLES, paths)}
    ota = available(site.ota_status)
    board = available(board_status)
    return {
        "board": board, "services": pids, "binaries": pins,
        "ota": {k: ota.get(k) for k in ("phase", "voice_active", "intercom_state", "trigger_attempts", "trigger_acks")} if ota is not None else None,
        "ota_window_file": os.path.lexists(site.window),
        "checks": {
            "bridge": available(lambda: site.probe(LOCAL + "/voice/healthz")) == b"ok\n",
            "gate": available(lambda: site.probe(GATE + "/voice/ws", expected=401)) is not None,
            "public_voice": available(lambda: site.probe(PUBLIC + "/voice/ws", expected=401)) is not None,
        },
    }


def backend_remote(args):
    if args in (["backend-plan"], ["backend-plan", "--gate-only"]):
        _, _, _, pins = backend_preflight(Site(), gate_only=len(args) == 2)
        say(f"Running voice SHA256 {pins[0]}; FX gate SHA256 {pins[1]}. No writes.")
        return
    if len(args) != 7 or args[0] != "backend-apply":
        raise Refuse("Invalid backend invocation")
    pins = tuple(hex64(p) for p in args[1:5])
    sizes = tuple(int(n) for n in args[5:7])
    if any(n < 64 or n > MAX_BACKEND for n in sizes):
        raise Refuse("Invalid backend artifact size")
    data = sys.stdin.buffer.read(sum(sizes) + 1)
    if len(data) != sum(sizes):
        raise Refuse("Invalid backend upload length")
    deploy_backend(Site(), pins[:2], pins[2:], [data[:sizes[0]], data[sizes[0]:]])


def remote_main():
    if sys.argv[1:] == ["status"]:
        return say(json.dumps(maintenance_snapshot(Site()), indent=2))
    if sys.argv[1:2] in (["backend-plan"], ["backend-apply"]):
        return backend_remote(sys.argv[1:])
    if len(sys.argv) != 10 or sys.argv[1] not in ("plan", "publish"):
        raise Refuse("Invalid worker invocation")
    mode, bv, be, bd, iv, ie, iid, voice, gate = sys.argv[1:]
    base, image = Image(version(bv), hex64(be), hex64(bd)), Image(version(iv), hex64(ie), hex64(iid))
    if tuple(map(int, iv.split('.'))) <= tuple(map(int, bv.split('.'))):
        raise Refuse("Candidate version must increase")
    pins = tuple(hex64(p) if p != "-" or mode == "publish" else None for p in (voice, gate))
    site = Site()
    if mode == "plan":
        preflight(site, base, *pins)
        say("Read-only preflight passed. No lock acquired, no file uploaded, no process restarted.")
    else:
        publish(site, base, image, pins, sys.stdin.buffer.read(MAX_IMAGE + 1))


def interrupted(*_):
    raise Refuse("Remote worker interrupted; inspect plan before retrying")


if __name__ == "__main__":
    for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGINT):
        signal.signal(sig, interrupted)
    try:
        remote_main()
    except Refuse as e:
        print(f"Infinix refused: {e}", file=sys.stderr)
        sys.exit(1)
    except (OSError, ValueError, KeyError, argparse.ArgumentTypeError) as e:
        # Never dump raw process env, HTTP bodies, credential URLs, or argv.
        print(f"Infinix preflight/transaction failed ({type(e).__name__}); inspect read-only plan", file=sys.stderr)
        sys.exit(1)
