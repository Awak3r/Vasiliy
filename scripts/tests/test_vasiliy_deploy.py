import contextlib
import datetime as dt
import fcntl
import importlib.util
import io
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

SCRIPTS = Path(__file__).resolve().parents[1]


class EntryPointTests(unittest.TestCase):
    def test_usage_lists_only_scoped_operations(self):
        p = subprocess.run(["python3", str(SCRIPTS / "vasiliy-deploy.py"), "--help"], capture_output=True, text=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn("{build,check,plan,publish,status,backend-plan,backend}", p.stdout)

    def test_legacy_publish_fails_before_esp_idf_or_arguments(self):
        p = subprocess.run(["bash", str(SCRIPTS / "vasiliy-ota.sh"), "publish"], capture_output=True, text=True)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn("vasiliy-deploy.py", p.stderr)



spec = importlib.util.spec_from_file_location("worker", SCRIPTS / "vasiliy_deploy_infinix.py")
w = importlib.util.module_from_spec(spec)
spec.loader.exec_module(w)


def app(version, elf):
    b = bytearray(8192)
    b[0] = 0xe9
    b[12:14] = b"\x09\x00"
    b[32:36] = b"\x32\x54\xcd\xab"
    b[48:48+len(version)] = version.encode()
    b[80:87] = b"xiaozhi"
    b[176:208] = bytes([elf]) * 32
    b[256:271] = b"quandong-s3-dev"
    return bytes(b)


class FakeSite(w.Site):
    def __init__(self, path):
        self.root = path
        self.panel = path / "panel"
        self.panel.mkdir()
        self.ota = path / "ota"
        self.ota.mkdir()
        self.window = self.panel / "ota-window.env"
        self.log = path / "voice.log"
        self.log.touch()
        self.bridge_pid = 100
        self.restarts = 0
        self.bridge = b"test v2 bridge with empty-ota2"
        self.gate = b"fixture v2 gate"
        self.base = w.describe(app("2.6.31", 1))
        self.data = app("2.6.32", 2)
        self.image = w.describe(self.data)
        self.pins = w.sha(self.bridge), w.sha(self.gate)
        self.env = {}
        self.phase = "inactive"
        self.connected = False
        self.active = False
        self.room = "empty"
        self.ready = True
        self.boots = True
        self.firmware = self.base.version
        self.append(f"OTA: boot reported version={self.base.version} ELF matched sha256={self.base.elf}")

    def append(self, text):
        with self.log.open("a") as f:
            f.write(f"2026/12/30 00:00:00 {text}\n")

    def pid(self, role):
        return self.bridge_pid if role == w.VOICE else 200 + w.SIBLINGS.index(role)

    def binary(self, pid, path):
        return self.bridge if path.name == "voice" else self.gate

    def voice_env(self, pid):
        return self.env

    def live_log(self, pid):
        return self.log

    def health(self):
        pass

    def ota_status(self):
        if self.phase is None:
            return None
        return {"phase": self.phase, "voice_active": self.active, "intercom_state": self.room,
                "from": self.base.version, "to": self.image.version,
                "deadline": self.env.get("VOICE_OTA_UNTIL"), "trigger_attempts": 0, "trigger_acks": 0}

    def status(self, name, key_name):
        if name == "board":
            return {"last_seen": w.now().isoformat(), "firmware": self.firmware, "connected": self.connected}
        return {"state": self.room}

    def restart(self):
        self.restarts += 1
        self.bridge_pid += 1
        self.env = dict(line.removeprefix("export ").split("=", 1) for line in self.window.read_text().splitlines())
        self.phase = "armed"
        if self.ready:
            self.append(f"OTA: ready {self.base.version} -> {self.image.version} until {self.env['VOICE_OTA_UNTIL']}")
            if self.boots:
                self.append(f"OTA: offering {self.base.version} -> {self.image.version}")
                self.append(f"OTA: boot reported version={self.image.version} ELF matched")
                self.firmware = self.image.version
                self.phase = "boot_confirmed"


class TransactionTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.site = FakeSite(Path(self.temp.name))
        sink = contextlib.redirect_stdout(io.StringIO())
        self.addCleanup(sink.__exit__, None, None, None)
        self.output = sink.__enter__()

    def publish(self, data=None):
        s = self.site
        w.publish(s, s.base, s.image, s.pins, s.data if data is None else data)

    def test_server_active_slot_blocks_before_writes_even_when_board_not_connected(self):
        self.site.active = True
        with self.assertRaisesRegex(w.Refuse, "active"):
            self.publish()
        self.assert_no_writes()

    def assert_no_writes(self):
        self.assertEqual(self.site.restarts, 0)
        self.assertEqual(list(self.site.panel.iterdir()), [])
        self.assertEqual(list(self.site.ota.iterdir()), [])


    def test_read_only_preflight_leaves_no_lock_env_or_artifact(self):
        self.assertEqual(w.preflight(self.site, self.site.base, *self.site.pins)[0], self.site.bridge_pid)
        self.assert_no_writes()

    def test_base_change_during_staging_does_not_restart_or_leave_env(self):
        s = self.site
        def changed(site, image, data):
            place = stage(site, image, data)
            site.append(f"OTA: boot reported version={site.base.version} ELF matched sha256={'f'*64}")
            return place
        stage = w.stage
        verify = s.verify_base
        def check_before_write(*args):
            self.assertFalse(s.window.exists(), "unverified base must never be visible to the runit launcher")
            return verify(*args)
        with mock.patch.object(w, "stage", side_effect=changed), mock.patch.object(s, "verify_base", side_effect=check_before_write):
            with self.assertRaisesRegex(w.Refuse, "version/ELF"):
                self.publish()
        self.assertEqual(s.restarts, 0)
        self.assertFalse(s.window.exists())

    def test_confirmed_boot_stages_exact_image_and_restarts_only_once(self):
        self.publish()
        self.assertEqual(self.site.restarts, 1)
        self.assertFalse(self.site.window.exists())
        self.assertEqual(list(self.site.panel.iterdir()), [self.site.panel / ".vasiliy-deploy.lock"])
        archive = self.site.ota / self.site.image.digest
        self.assertTrue(w.private_regular(archive))
        self.assertEqual(archive.read_bytes(), self.site.data)
        self.assertEqual(self.site.env["VOICE_OTA_SOURCE_ELF"], self.site.base.elf)
        self.assertEqual(self.site.env["VOICE_OTA_IMAGE"], str(archive))
        self.assertIn("exact target ELF matched; offer closed", self.output.getvalue())
        # Old-style ELF-matched marker remains sufficient while the matching
        # runtime status and exact on-disk signed artifact are available.
        w.preflight(self.site, self.site.image, *self.site.pins)

    def test_wrong_bytes_refused_before_any_writes(self):
        with self.assertRaisesRegex(w.Refuse, "authorized image"):
            self.publish(self.site.data[:-1] + b"x")
        self.assert_no_writes()

    def test_wrong_elf_and_intercom_are_both_rejected(self):
        self.site.append(f"OTA: boot reported version={self.site.base.version} ELF matched sha256={'f'*64}")
        with self.assertRaisesRegex(w.Refuse, "version/ELF"):
            self.publish()
        self.assert_no_writes()
        self.site.append(f"OTA: boot reported version={self.site.base.version} ELF matched sha256={self.site.base.elf}")
        self.site.room = "queued"
        with self.assertRaisesRegex(w.Refuse, "Intercom"):
            self.publish()
        self.assert_no_writes()

    def test_voice_marker_and_old_status_fallback_never_allow_arming(self):
        s = self.site
        s.bridge = b"old voice, ota!"
        s.phase = None
        plan_pins = w.sha(s.bridge), w.sha(s.gate)
        with self.assertRaisesRegex(w.Refuse, "legacy arming is disabled"):
            w.publish(s, s.base, s.image, plan_pins, s.data)
        self.assert_no_writes()

    def test_in_memory_offer_and_expired_possible_transfer_block(self):
        for phase in ("armed", "offered", "expired"):
            self.site.phase = phase
            with self.assertRaisesRegex(w.Refuse, "transfer may be in progress"):
                self.publish()
            self.assert_no_writes()

    def test_existing_env_and_mismatched_pin_do_not_write(self):
        self.site.window.write_text("existing")
        with self.assertRaisesRegex(w.Refuse, "already exists"):
            self.publish()
        self.assertEqual(self.site.window.read_text(), "existing")
        self.assertEqual(self.site.restarts, 0)
        self.site.window.unlink()
        self.site.pins = self.site.pins[0], "a" * 64
        with self.assertRaisesRegex(w.Refuse, "pretested"):
            self.publish()
        self.assert_no_writes()

    def test_existing_lock_blocks_before_upload(self):
        lockpath = self.site.panel / ".vasiliy-deploy.lock"
        with lockpath.open("wb") as lock:
            lockpath.chmod(0o600)
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with self.assertRaisesRegex(w.Refuse, "owns the OTA lock"):
                self.publish()
        self.assertEqual(list(self.site.ota.iterdir()), [])
        self.assertEqual(self.site.restarts, 0)

    def test_publication_without_hard_link_support(self):
        with mock.patch.object(w.os, "link", side_effect=AttributeError("not exported on Android"), create=True):
            dest = w.stage(self.site, self.site.image, self.site.data)
            self.assertEqual(dest.read_bytes(), self.site.data)
            with mock.patch.object(w, "watch"):
                w.publish(self.site, self.site.base, self.site.image, self.site.pins, self.site.data)
        self.assertFalse(self.site.window.exists())

    def test_bad_existing_content_address_is_not_replaced(self):
        dest = self.site.ota / self.site.image.digest
        dest.write_bytes(b"not the candidate")
        dest.chmod(0o600)
        with self.assertRaisesRegex(w.Refuse, "different bytes"):
            self.publish()
        self.assertEqual(dest.read_bytes(), b"not the candidate")
        self.assertEqual(list(self.site.ota.iterdir()), [dest])
        self.assertFalse(self.site.window.exists())
        self.assertEqual(self.site.restarts, 0)

    def test_startup_failure_cleans_our_env_without_second_restart(self):
        s = self.site
        s.ready = False
        clock = FakeClock()
        with clock.install():
            with self.assertRaisesRegex(w.Refuse, "No fresh"):
                self.publish()
        self.assertFalse(s.window.exists())
        self.assertEqual(s.restarts, 1)
        self.assertIn("may exist until", self.output.getvalue())

    def test_watch_expiry_closes_new_requests_without_restarting_transfer(self):
        s = self.site
        s.boots = False
        clock = FakeClock()
        original = s.ota_status
        def expire():
            if s.phase == "armed" and s.env.get("VOICE_OTA_UNTIL", "z") <= w.utc(clock.now()):
                s.phase = "expired"
            return original()
        with clock.install(), mock.patch.object(s, "ota_status", side_effect=expire):
            with self.assertRaisesRegex(w.Refuse, "without confirmed boot"):
                self.publish()
        self.assertFalse(s.window.exists())
        self.assertEqual(s.restarts, 1)
        self.assertNotIn("Authenticated boot confirmed", self.output.getvalue())


class FakeClock:
    def __init__(self):
        self.seconds = 0
        self.epoch = w.now().replace(microsecond=0)

    def now(self):
        return self.epoch + dt.timedelta(seconds=self.seconds)

    def sleep(self, seconds):
        self.seconds += seconds

    @contextlib.contextmanager
    def install(self):
        with mock.patch.object(w, "now", self.now), mock.patch.object(w, "time", self):
            yield

    def monotonic(self):
        return self.seconds


class CLIFixtureTests(unittest.TestCase):
    """Real CLI with disposable SSH/ESP-IDF boundary fixtures; never contacts any host."""

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        (self.root / "server/voice").mkdir(parents=True)
        sd = self.root / "scripts"
        sd.mkdir()
        self.cli = sd / "vasiliy-deploy.py"
        for name in (self.cli.name, "vasiliy_deploy_infinix.py"):
            shutil.copyfile(SCRIPTS / name, sd / name)
        (sd / "vasiliy-ota.sh").write_text('printf "%s\\n" "$*" >>"$CHECK_CALLS"\n')
        self.ssh_capture = self.root / "ssh_calls"
        self.check_capture = self.root / "check_calls"
        self.go_capture = self.root / "go_calls"
        for name, script in {
            "ssh": '#!/bin/sh\nprintf "%s\\n" "$*" >"$SSH_CALLS"\ncat >"$SSH_IMAGE"\n',
            "go": '#!/bin/sh\nprintf "%s\\n" "$*" >"$GO_CALLS"\n',
        }.items():
            path = self.root / name
            path.write_text(script)
            path.chmod(0o755)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}", SSH_CALLS=str(self.ssh_capture),
                        SSH_IMAGE=str(self.root / "uploaded"), CHECK_CALLS=str(self.check_capture),
                        GO_CALLS=str(self.go_capture))
        self.base = self.root / "base"
        self.new = self.root / "new"
        for path, data in ((self.base, app("2.6.30", 1)), (self.new, app("2.6.31", 2))):
            path.mkdir()
            (path / "xiaozhi.bin").write_bytes(data)
        self.approve = w.sha((self.new / "xiaozhi.bin").read_bytes())
        self.args = ("--voice-sha256", "a" * 64, "--gate-sha256", "b" * 64, "--confirm-quiet")

    def cli_run(self, *args):
        return subprocess.run(["python3", str(self.cli), *map(str, args)], text=True, capture_output=True, env=self.env)

    def test_build_and_check_delegate_by_explicit_paths(self):
        for mode, target in (("build", "2.6.31"), ("check", self.new)):
            p = self.cli_run(mode, self.base, target)
            self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.check_capture.read_text().splitlines(), [f"build {self.base} 2.6.31", f"check {self.base} {self.new}"])
        self.assertFalse(self.ssh_capture.exists())

    def test_plan_never_sends_image(self):
        offline = self.cli_run("plan", self.base, self.new, "--offline")
        self.assertEqual(offline.returncode, 0, offline.stderr)
        self.assertFalse(self.ssh_capture.exists())
        p = self.cli_run("plan", self.base, self.new)
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertIn("StrictHostKeyChecking=yes", self.ssh_capture.read_text())
        self.assertEqual((self.root / "uploaded").read_bytes(), b"")
        self.assertFalse(self.check_capture.exists())

    def test_wrong_digest_and_missing_manual_ack_do_not_contact_ssh(self):
        for digest, manual in (("e" * 64, ("--manual-reboot",)), (self.approve, ())):
            p = self.cli_run("publish", self.base, self.new, *self.args, "--approve-sha256", digest, *manual)
            self.assertNotEqual(p.returncode, 0, p.stdout)
        self.assertFalse(self.ssh_capture.exists())
        self.assertFalse(self.check_capture.exists())

    def test_approved_publish_checks_then_sends_only_exact_image(self):
        p = self.cli_run("publish", self.base, self.new, *self.args, "--approve-sha256", self.approve, "--manual-reboot")
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(self.check_capture.read_text().strip(), f"check {self.base} {self.new}")
        self.assertIn("./cmd/fxvoice", self.go_capture.read_text())
        self.assertEqual((self.root / "uploaded").read_bytes(), (self.new / "xiaozhi.bin").read_bytes())
