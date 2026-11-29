import json
import os
from pathlib import Path
import subprocess
import sqlite3
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import gatewayctl as ctl


class OperationTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.home = Path(self.temp.name)
        root = self.home / "releases-root"
        etc = self.home / "etc"
        data = self.home / "state"
        for folder in (root, etc, data):
            folder.mkdir()
        settings = patch.multiple(ctl, ROOT=root, ETC=etc, DATA=data, TRIAL=root / "trial.json",
                                  RESTORE_PLAN=root / "restore.json", CURRENT=root / "current")
        settings.start()
        self.addCleanup(settings.stop)
        self.service = Mock()
        service_patch = patch.object(ctl, "control", self.service)
        service_patch.start()
        self.addCleanup(service_patch.stop)
        boot_patch = patch.object(ctl, "boot_id", return_value="this-boot")
        boot_patch.start()
        self.addCleanup(boot_patch.stop)

    def fake_release(self, version):
        release = ctl.ROOT / "releases" / version
        release.mkdir(parents=True)
        (release / "gateway").write_bytes(b"program")

    def test_signed_upgrade_and_failed_candidate_revert(self):
        self.fake_release("1.0.0")
        ctl.select_release("1.0.0")
        body = self.home / "body"
        body.mkdir()
        (body / "web").mkdir()
        (body / "web/index.html").write_text("frontend")
        (body / "gateway").write_bytes(b"new program")
        (body / "release.json").write_text(json.dumps({"version": "1.0.1",
                                                        "target": ctl.ARCH[ctl.platform.machine()]}))
        archive = self.home / "release.tar.gz"
        with tarfile.open(archive, "w:gz") as package:
            for entry in body.iterdir():
                package.add(entry, arcname=entry.name)
        private = self.home / "key.pem"
        public = ctl.ROOT / "release.pub"
        signature = self.home / "release.sig"
        subprocess.run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048",
                        "-out", str(private)], check=True, capture_output=True)
        subprocess.run(["openssl", "pkey", "-in", str(private), "-pubout", "-out", str(public)], check=True)
        signature.write_bytes(b"bad-signature")
        with self.assertRaises(subprocess.CalledProcessError):
            ctl.upgrade(str(archive), str(signature))
        self.service.assert_not_called()
        subprocess.run(["openssl", "dgst", "-sha256", "-sign", str(private),
                        "-out", str(signature), str(archive)], check=True)

        def ready(version):
            if version == "1.0.1":
                raise RuntimeError("candidate not ready")

        with patch.object(ctl, "wait_ready", side_effect=ready):
            with self.assertRaises(RuntimeError):
                ctl.upgrade(str(archive), str(signature))
        self.assertEqual(ctl.current_version(), "1.0.0")
        self.assertFalse(ctl.TRIAL.exists())
        self.assertEqual((ctl.ROOT / "releases/1.0.1/web/index.html").read_text(), "frontend")

    def test_recover_after_power_cut_mid_activation(self):
        for version in ("old", "candidate"):
            self.fake_release(version)
        ctl.select_release("candidate")
        ctl.atomic_json(ctl.TRIAL, {"previous": "old", "candidate": "candidate", "boot": "prior-boot"})
        ctl.recover(boot=True)
        self.assertEqual(ctl.current_version(), "old")
        self.assertFalse(ctl.TRIAL.exists())
        self.service.assert_not_called()

    def test_signed_backup_restore_and_control_pause(self):
        config = ctl.ETC / "config.yaml"
        config.write_text("original")
        ctl.bootstrap_identity()
        record = ctl.DATA / "devices.db"
        record.write_text("original-state")
        with sqlite3.connect(ctl.DATA / "auth.db") as db:
            db.execute("CREATE TABLE sessions (id TEXT)")
            db.execute("INSERT INTO sessions VALUES ('previous-token')")
        backup = self.home / "state.tar.gz"
        with patch.object(ctl, "active", return_value=True), patch.object(ctl, "wait_ready"):
            ctl.backup(backup)
        self.assertEqual(backup.stat().st_mode & 0o777, 0o600)
        config.write_text("updated")
        record.write_text("updated-state")
        account = SimpleNamespace(pw_uid=os.getuid(), pw_gid=os.getgid())
        with patch.object(ctl.pwd, "getpwnam", return_value=account), patch.object(ctl, "wait_ready"):
            ctl.restore(backup)
            self.assertEqual(config.read_text(), "original")
            self.assertEqual(record.read_text(), "original-state")
            with sqlite3.connect(ctl.DATA / "auth.db") as db:
                self.assertEqual(db.execute("SELECT count(*) FROM sessions").fetchone()[0], 0)
            self.assertGreater(int((ctl.DATA / "control-suspended-until").read_text()), ctl.time.time())
            self.assertFalse(ctl.RESTORE_PLAN.exists())
            with backup.open("ab") as handle:
                handle.write(b"tampered")
            with self.assertRaises(ValueError):
                ctl.restore(backup)

    def test_recover_interrupted_directory_swap(self):
        plan = []
        for target in (ctl.ETC, ctl.DATA):
            old = target.with_name(target.name + ".previous")
            staged = target.with_name(target.name + ".restore")
            (target / "previous-value").write_text("original")
            staged.mkdir()
            (staged / "candidate-value").write_text("pending")
            plan.append([str(path) for path in (target, old, staged)])
        os.replace(ctl.ETC, Path(plan[0][1]))  # Power loss between the two renames.
        ctl.atomic_json(ctl.RESTORE_PLAN, {"boot": "prior-boot", "directories": plan})
        ctl.recover(boot=True)
        for target in (ctl.ETC, ctl.DATA):
            self.assertEqual((target / "previous-value").read_text(), "original")
        self.assertFalse(ctl.RESTORE_PLAN.exists())
        self.service.assert_not_called()

    def test_archive_rejects_path_escape_and_symbolic_links(self):
        for name in ("../escape", "web/linked"):
            archive = self.home / "bad.tar.gz"
            with tarfile.open(archive, "w:gz") as package:
                member = tarfile.TarInfo(name)
                member.type = tarfile.SYMTYPE
                member.linkname = "/etc/passwd"
                package.addfile(member)
            with self.assertRaises(ValueError):
                ctl.extract_archive(archive, self.home, {"web"}, 1024)


if __name__ == "__main__":
    unittest.main()
