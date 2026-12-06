#!/usr/bin/env python3
"""Linux appliance deployment and local maintenance commands."""
import argparse
import contextlib
import fcntl
import glob
import hmac
import hashlib
import json
import os
from pathlib import Path
import platform
import pwd
import re
import shutil
import socket
import ssl
import sqlite3
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.parse
import urllib.request
import uuid

ROOT = Path(os.environ.get("MAIEN_RELEASE_ROOT", "/opt/maien-gateway"))
ETC = Path(os.environ.get("MAIEN_CONFIG_DIR", "/etc/maien-gateway"))
DATA = Path(os.environ.get("MAIEN_DATA_DIR", "/var/lib/maien-gateway"))
READY_URL = os.environ.get("MAIEN_READY_URL", "http://127.0.0.1:8081")
UNIT = "maien-gateway.service"
ACCOUNT = "maien-gateway"
TRIAL = ROOT / "trial.json"
RESTORE_PLAN = ROOT / "restore.json"
CURRENT = ROOT / "current"
VERSION = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}\Z")
ARCH = {"aarch64": "linux-arm64", "arm64": "linux-arm64",
        "armv7l": "linux-armv7", "x86_64": "linux-amd64", "AMD64": "linux-amd64"}


def run(*args, **kwargs):
    return subprocess.run(args, check=True, timeout=90, **kwargs)


def control(action):
    run("systemctl", action, UNIT)


def active():
    return subprocess.run(("systemctl", "is-active", "--quiet", UNIT), timeout=10).returncode == 0


def boot_id():
    return Path("/proc/sys/kernel/random/boot_id").read_text().strip()


def atomic_json(path, value, mode=None):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as temp:
        try:
            json.dump(value, temp)
            temp.flush()
            if mode is not None:
                os.chmod(temp.name, mode)
            os.fsync(temp.fileno())
            os.replace(temp.name, path)
            sync_dir(path.parent)
        finally:
            Path(temp.name).unlink(missing_ok=True)


def sync_dir(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def sync_tree(root):
    for parent, _, files in os.walk(root, topdown=False):
        for name in files:
            with (Path(parent) / name).open("rb") as handle:
                os.fsync(handle.fileno())
        sync_dir(Path(parent))


@contextlib.contextmanager
def locked():
    ROOT.mkdir(parents=True, exist_ok=True)
    with (ROOT / "maintenance.lock").open("a") as handle:
        fcntl.flock(handle, fcntl.LOCK_EX)
        yield


def select_release(version):
    if version is None:
        CURRENT.unlink(missing_ok=True)
    else:
        valid_version(version)
        if not (ROOT / "releases" / version / "gateway").is_file():
            raise ValueError(f"Release {version} is missing")
        link = ROOT / (".current-" + uuid.uuid4().hex)
        try:
            link.symlink_to(Path("releases") / version)
            os.replace(link, CURRENT)
        finally:
            link.unlink(missing_ok=True)
    sync_dir(ROOT)


def current_version():
    return CURRENT.resolve().name if CURRENT.is_symlink() else None


def valid_version(version):
    if not isinstance(version, str) or not VERSION.fullmatch(version):
        raise ValueError("Invalid release version")


def wait_ready(expected=None, timeout=45):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            result = read_local("/ready")
            if result.get("ready") and (expected is None or result.get("version") == expected):
                return
        except (OSError, ValueError):
            pass
        time.sleep(1)
    raise RuntimeError(f"Gateway did not become ready (expected version: {expected})")


def read_local(path):
    with urllib.request.urlopen(READY_URL + path, timeout=2) as response:
        return json.loads(response.read(1 << 20))


def verified_download(source, target, max_bytes):
    if "://" not in source:
        with open(source, "rb") as reader:
            copy_limited(reader, target, max_bytes)
        return
    if urllib.parse.urlparse(source).scheme != "https":
        raise ValueError("Release downloads require HTTPS")
    class HTTPSRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):
            if urllib.parse.urlparse(newurl).scheme != "https":
                raise ValueError("Release download redirected away from HTTPS")
            return super().redirect_request(req, fp, code, msg, headers, newurl)

    with urllib.request.build_opener(HTTPSRedirect()).open(source, timeout=15) as response:
        copy_limited(response, target, max_bytes)


def copy_limited(reader, target, max_bytes):
    with target.open("xb") as output:
        remaining = max_bytes
        while chunk := reader.read(min(1 << 20, remaining + 1)):
            remaining -= len(chunk)
            if remaining < 0:
                raise ValueError("Input exceeds the permitted size")
            output.write(chunk)


def extract_archive(archive, destination, allowed, ceiling):
    seen = set()
    size = 0
    with tarfile.open(archive, "r:gz") as package:
        for member in package:
            parts = Path(member.name).parts
            if not parts or parts[0] not in allowed or ".." in parts or parts in seen:
                raise ValueError(f"Invalid archive entry: {member.name}")
            seen.add(parts)
            size += member.size
            if size > ceiling or len(seen) > 100000:
                raise ValueError("Archive exceeds limits")
            target = destination.joinpath(*parts)
            if member.isdir():
                target.mkdir(parents=True, exist_ok=True)
                target.chmod(0o755)
            elif member.isfile():
                target.parent.mkdir(parents=True, exist_ok=True)
                with package.extractfile(member) as src, target.open("xb") as dst:
                    shutil.copyfileobj(src, dst)
                target.chmod(0o755 if member.mode & 0o111 else 0o644)
            else:
                raise ValueError(f"Archive entry is not a regular file or directory: {member.name}")


def start_trial(version):
    previous = current_version()
    atomic_json(TRIAL, {"previous": previous, "candidate": version, "boot": boot_id()})
    try:
        control("stop")
        select_release(version)
        control("start")
        wait_ready(version)
    except (OSError, ValueError, subprocess.SubprocessError, RuntimeError):
        control("stop")
        select_release(previous)
        if previous is not None:
            control("start")
            wait_ready(previous)
        clear_trial()
        raise
    clear_trial()


def clear_trial():
    TRIAL.unlink(missing_ok=True)
    sync_dir(ROOT)


def recover(boot=False):
    recover_restore(boot)
    if not TRIAL.exists():
        return
    plan = json.loads(TRIAL.read_text())
    if boot and plan["boot"] == boot_id():
        # The starting systemd job may be a child of the live upgrade transaction.
        return
    if boot:
        select_release(plan["previous"])
        clear_trial()
        return
    control("stop")
    select_release(plan["previous"])
    if plan["previous"] is not None:
        control("start")
        wait_ready(plan["previous"])
    clear_trial()


def upgrade(bundle, signature):
    recover()
    releases = ROOT / "releases"
    releases.mkdir(exist_ok=True)
    releases.chmod(0o755)
    with tempfile.TemporaryDirectory(dir=releases, prefix=".stage-") as directory:
        stage = Path(directory)
        archive, sig = stage / "release.tar.gz", stage / "release.sig"
        verified_download(bundle, archive, 250 << 20)
        verified_download(signature, sig, 64 << 10)
        run("openssl", "dgst", "-sha256", "-verify", str(ROOT / "release.pub"),
            "-signature", str(sig), str(archive))
        content = stage / "content"
        content.mkdir()
        content.chmod(0o755)
        extract_archive(archive, content, {"release.json", "gateway", "web"}, 750 << 20)
        release = json.loads((content / "release.json").read_text())
        version = release.get("version")
        valid_version(version)
        if release.get("target") != ARCH.get(platform.machine()):
            raise ValueError("Release architecture does not match the device")
        if not (content / "gateway").is_file() or not (content / "web/index.html").is_file():
            raise ValueError("Release must include the gateway and the matching Web UI")
        final = releases / version
        if final.exists():
            raise ValueError(f"Release {version} already exists; use rollback to select it")
        (content / "gateway").chmod(0o755)
        sync_tree(content)
        os.replace(content, final)
        sync_dir(releases)
    start_trial(version)
    print(f"Active release: {version}")


# ---- Web 提交的升级申请 ------------------------------------------------------------------
# 网关以普通账号运行且系统目录只读，不能自己安装版本。管理员在 Web 上传签名包后，网关只把文件放进
# 数据目录的 upgrade/ 并写一个申请文件；maien-upgrade.path 发现申请后启动本命令，由 root 执行
# 与命令行相同的 upgrade / rollback（签名校验、试运行、失败回滚都沿用上面的实现）。
# 申请目录归网关账号所有，所以这里把里面的一切都当作不可信输入：只读固定文件名、不跟随符号链接、
# 必须是网关账号拥有的普通文件、限制大小；包的真伪只取决于 ROOT/release.pub 的签名校验。
SPOOL_REQUEST_MAX = 4096
SPOOL_BUNDLE_MAX = 250 << 20
SPOOL_SIGNATURE_MAX = 64 << 10


def spool_dir():
    return DATA / "upgrade"


def account_uid():
    return pwd.getpwnam(ACCOUNT).pw_uid


def open_spool_file(path, limit):
    """以只读方式打开网关账号放进申请目录的文件；符号链接、非普通文件、属主不对或过大都拒绝"""
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    try:
        info = os.fstat(fd)
        if not stat.S_ISREG(info.st_mode):
            raise ValueError(f"{path.name} is not a regular file")
        if info.st_uid != account_uid():
            raise ValueError(f"{path.name} is not owned by the gateway account")
        if info.st_size > limit:
            raise ValueError(f"{path.name} exceeds the permitted size")
        return os.fdopen(fd, "rb")
    except BaseException:
        os.close(fd)
        raise


def write_upgrade_status(**fields):
    spool = spool_dir()
    if spool.is_dir() and not spool.is_symlink():
        # 0644：网关账号要读取它来显示结果
        atomic_json(spool / "status.json", fields, mode=0o644)


def apply_request():
    request_file = spool_dir() / "request.json"
    try:
        with open_spool_file(request_file, SPOOL_REQUEST_MAX) as handle:
            request = json.loads(handle.read(SPOOL_REQUEST_MAX + 1))
    except FileNotFoundError:
        return
    except (OSError, ValueError) as err:
        # 申请本身有问题：先删掉，避免 path 单元反复触发
        with contextlib.suppress(OSError):
            request_file.unlink()
        write_upgrade_status(phase="failed", message=f"Invalid request: {err}", finished_at=int(time.time()))
        raise ValueError(f"Invalid request: {err}") from err
    # 先删申请再处理，处理中崩溃也不会重复执行
    request_file.unlink(missing_ok=True)

    kind = request.get("kind") if isinstance(request, dict) else None
    status = {"kind": kind, "version": request.get("version") if isinstance(request, dict) else None,
              "requested_by": str(request.get("requested_by", ""))[:64] if isinstance(request, dict) else "",
              "started_at": int(time.time()), "previous": current_version()}
    write_upgrade_status(phase="applying", **status)
    try:
        if kind == "upgrade":
            apply_staged_upgrade()
        elif kind == "rollback":
            valid_version(status["version"])
            with locked():
                recover()
                start_trial(status["version"])
        else:
            raise ValueError(f"Unknown request kind: {kind!r}")
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.SubprocessError, tarfile.TarError) as err:
        current = current_version()
        write_upgrade_status(phase="failed", message=str(err), current=current,
                             reverted=current is not None and current == status["previous"],
                             finished_at=int(time.time()), **status)
        raise
    finally:
        for name in ("release.tar.gz", "release.sig"):
            with contextlib.suppress(OSError):
                (spool_dir() / "incoming" / name).unlink()
    write_upgrade_status(phase="succeeded", current=current_version(), finished_at=int(time.time()), **status)


def apply_staged_upgrade():
    incoming = spool_dir() / "incoming"
    ROOT.mkdir(parents=True, exist_ok=True)
    # 先复制到只有 root 能写的临时目录，之后校验和解压都只面对这份副本，网关账号换文件也无效
    with tempfile.TemporaryDirectory(dir=ROOT, prefix=".incoming-") as directory:
        copies = []
        for name, limit in (("release.tar.gz", SPOOL_BUNDLE_MAX), ("release.sig", SPOOL_SIGNATURE_MAX)):
            target = Path(directory) / name
            with open_spool_file(incoming / name, limit) as source:
                copy_limited(source, target, limit)
            copies.append(str(target))
        with locked():
            bootstrap_identity()
            upgrade(*copies)


def bootstrap_identity():
    identity = DATA / "gateway-id"
    if not identity.exists():
        atomic_json(identity, {"id": str(uuid.uuid4())})
        identity.chmod(0o644)


def backup_integrity(archive):
    key_path = ROOT / "backup.key"
    if not key_path.exists():
        fd = os.open(key_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "wb") as key:
            key.write(os.urandom(32))
            key.flush()
            os.fsync(key.fileno())
        sync_dir(ROOT)
    state = hmac.new(key_path.read_bytes(), digestmod=hashlib.sha256)
    with open(archive, "rb") as data:
        while chunk := data.read(1 << 20):
            state.update(chunk)
    return state.hexdigest()


def check_backup_tree():
    for base in (ETC, DATA):
        for parent, directories, files in os.walk(base, followlinks=False):
            for name in directories + files:
                p = Path(parent) / name
                if p.is_symlink() or not (p.is_dir() or p.is_file()):
                    raise ValueError(f"Unsupported backup entry: {p}")


def backup(target):
    recover()
    target = Path(target).absolute()
    target = target.parent.resolve() / target.name
    signature = target.with_name(target.name + ".mac")
    if target.is_relative_to(ETC) or target.is_relative_to(DATA) or target.exists() or signature.exists():
        raise ValueError("Choose a new backup path outside the data and configuration directories")
    was_active = active()
    if was_active:
        control("stop")
    try:
        check_backup_tree()
        with tempfile.NamedTemporaryFile(dir=target.parent, delete=False) as output:
            temp = Path(output.name)
        try:
            with tarfile.open(temp, "w:gz") as package:
                package.add(ETC, arcname="config")
                package.add(DATA, arcname="state")
            with temp.open("rb") as handle:
                os.fsync(handle.fileno())
            stamp = backup_integrity(temp)
            os.link(temp, target)
            try:
                fd = os.open(signature, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
                with os.fdopen(fd, "w") as handle:
                    handle.write(stamp + "\n")
                    handle.flush()
                    os.fsync(handle.fileno())
            except OSError:
                target.unlink(missing_ok=True)
                raise
            sync_dir(target.parent)
        finally:
            temp.unlink(missing_ok=True)
    finally:
        if was_active:
            control("start")
            wait_ready(current_version())
    print(f"Backup saved to {target}")


def recover_restore(boot):
    if not RESTORE_PLAN.exists():
        return
    plan = json.loads(RESTORE_PLAN.read_text())
    if boot and plan["boot"] == boot_id():
        return
    if not boot:
        control("stop")
    for item in reversed(plan["directories"]):
        target, old, staged = map(Path, item)
        if old.exists():
            if target.exists():
                shutil.rmtree(target)
            os.replace(old, target)
            sync_dir(target.parent)
        if staged.exists():
            shutil.rmtree(staged)
    RESTORE_PLAN.unlink()
    sync_dir(ROOT)
    if not boot:
        control("start")
        wait_ready(current_version())


def restore(archive):
    recover()
    archive = Path(archive)
    signature = archive.with_name(archive.name + ".mac").read_text().strip()
    user = pwd.getpwnam(ACCOUNT)
    with tempfile.TemporaryDirectory() as directory:
        checked = Path(directory) / "backup.tar.gz"
        with archive.open("rb") as source:
            copy_limited(source, checked, 64 << 30)
        if not hmac.compare_digest(signature, backup_integrity(checked)):
            raise ValueError("Backup authentication failed")
        stage = Path(directory) / "content"
        stage.mkdir()
        extract_archive(checked, stage, {"config", "state"}, 64 << 30)
        if not (stage / "config/config.yaml").is_file() or not (stage / "state").is_dir():
            raise ValueError("Backup is missing configuration or state")
        restored_id = stage / "state/gateway-id"
        existing_id = DATA / "gateway-id"
        if existing_id.exists() and (not restored_id.exists() or restored_id.read_bytes() != existing_id.read_bytes()):
            raise ValueError("Restore requires a backup from this gateway identity")
        prepared = []
        suffix = uuid.uuid4().hex
        try:
            for name, target in (("config", ETC), ("state", DATA)):
                new = target.with_name(target.name + ".restore-" + suffix)
                old = target.with_name(target.name + ".previous-" + suffix)
                prepared.append((target, old, new))
                shutil.copytree(stage / name, new)
                for entry in [new, *new.rglob("*")]:
                    os.chown(entry, user.pw_uid, user.pw_gid)
                    entry.chmod(0o750 if entry.is_dir() else 0o600)
                sync_tree(new)
            auth_db = prepared[1][2] / "auth.db"
            if auth_db.is_file():
                with contextlib.closing(sqlite3.connect(auth_db)) as db, db:
                    db.execute("DELETE FROM sessions")
                sync_tree(prepared[1][2])
            control("stop")
            try:
                # A restored snapshot can omit recent idempotency records. Block downlinks
                # until requests that were valid before the restore can no longer be replayed.
                cutoff = prepared[1][2] / "control-suspended-until"
                cutoff.write_text(str(int(time.time()) + 301))
                os.chown(cutoff, user.pw_uid, user.pw_gid)
                cutoff.chmod(0o600)
                with cutoff.open("rb") as handle:
                    os.fsync(handle.fileno())
                sync_dir(cutoff.parent)
                atomic_json(RESTORE_PLAN, {"boot": boot_id(),
                    "directories": [[str(path) for path in item] for item in prepared]})
                for target, old, new in prepared:
                    os.replace(target, old)
                    os.replace(new, target)
                    sync_dir(target.parent)
                control("start")
                wait_ready(current_version())
            except (OSError, RuntimeError, subprocess.SubprocessError):
                if RESTORE_PLAN.exists():
                    recover_restore(False)
                else:
                    control("start")
                raise
            RESTORE_PLAN.unlink()
            sync_dir(ROOT)
            for _, old, _ in prepared:
                shutil.rmtree(old)
        finally:
            if not RESTORE_PLAN.exists():
                for _, _, new in prepared:
                    if new.exists():
                        shutil.rmtree(new)


def diagnostics():
    report = {"version": current_version(), "architecture": platform.machine()}
    try:
        health = read_local("/health")
        report["health"] = {name: value.get("status") for name, value in health.get("components", {}).items()}
    except (OSError, ValueError):
        report["health"] = {"gateway": "unavailable"}
    try:
        storage = read_local("/storage")
        fields = {"pending", "lost", "lag_seconds", "delivered_points", "failed_batches", "discarded_messages"}
        if isinstance(storage.get("sinks"), list):
            report["sink_queues"] = [{key: value for key, value in stats.items()
                if key == "name" or key in fields and isinstance(value, (int, float))}
                for stats in storage["sinks"] if isinstance(stats, dict)]

    except (OSError, ValueError):
        report["storage"] = "unavailable"
    try:
        journal = run("journalctl", "--unit", UNIT, "--no-pager", "-n", "60", "-o", "json",
                      capture_output=True, text=True).stdout
        report["recent_log_summary"] = [
            {"timestamp_usec": entry.get("__REALTIME_TIMESTAMP"), "priority": entry.get("PRIORITY")}
            for entry in (json.loads(line) for line in journal.splitlines() if line.strip())
        ]
    except (OSError, ValueError, subprocess.SubprocessError):
        pass
    disk = shutil.disk_usage(DATA)
    report["disk"] = {"total_bytes": disk.total, "free_bytes": disk.free}
    print(json.dumps(report, ensure_ascii=False, indent=2))


def commission(host=None, port=None):
    serial = sorted(set(glob.glob("/dev/serial/by-id/*") + glob.glob("/dev/ttyUSB*") + glob.glob("/dev/ttyACM*")))
    result = {"serial_ports": serial, "network": run("ip", "-brief", "address", capture_output=True, text=True).stdout}
    if (host is None) != (port is None):
        raise ValueError("Pass both --host and --port")
    if host is not None:
        try:
            with socket.create_connection((host, port), timeout=3):
                result["tcp"] = "connected"
        except OSError as err:
            result["tcp"] = str(err)
    print(json.dumps(result, ensure_ascii=False, indent=2))


def heartbeat():
    identity = json.loads((DATA / "gateway-id").read_text())["id"]
    try:
        state = read_local("/ready")
    except (OSError, ValueError):
        state = {"ready": False, "version": current_version()}
    body = {"id": identity, "version": state.get("version"), "ready": bool(state.get("ready"))}
    url = os.environ.get("MAIEN_HEARTBEAT_URL")
    if not url:
        print(json.dumps(body))
        return
    if urllib.parse.urlparse(url).scheme != "https":
        raise ValueError("Fleet heartbeats require HTTPS")
    context = ssl.create_default_context(cafile=os.environ.get("MAIEN_HEARTBEAT_CA"))
    context.load_cert_chain(os.environ["MAIEN_HEARTBEAT_CERT"], os.environ["MAIEN_HEARTBEAT_KEY"])

    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):
            return None

    opener = urllib.request.build_opener(NoRedirect, urllib.request.HTTPSHandler(context=context))
    req = urllib.request.Request(url, data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
    with opener.open(req, timeout=10):
        pass


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    deploy = sub.add_parser("upgrade")
    deploy.add_argument("bundle")
    deploy.add_argument("signature")
    sub.add_parser("rollback").add_argument("version")
    sub.add_parser("backup").add_argument("archive")
    restore_args = sub.add_parser("restore")
    restore_args.add_argument("archive")
    restore_args.add_argument("--confirm", required=True, action="store_true")
    sub.add_parser("apply-request")
    sub.add_parser("recover").add_argument("--boot", action="store_true")
    sub.add_parser("diagnostics")
    sub.add_parser("heartbeat")
    site = sub.add_parser("commission")
    site.add_argument("--host")
    site.add_argument("--port", type=int)
    args = parser.parse_args()
    try:
        if args.action == "diagnostics":
            diagnostics()
        elif args.action == "heartbeat":
            heartbeat()
        elif args.action == "commission":
            commission(args.host, args.port)
        elif args.action == "apply-request":
            apply_request()
        elif args.action == "recover" and args.boot:
            recover(boot=True)
        else:
            with locked():
                if args.action == "upgrade":
                    bootstrap_identity()
                    upgrade(args.bundle, args.signature)
                elif args.action == "rollback":
                    recover()
                    start_trial(args.version)
                elif args.action == "recover":
                    recover()
                elif args.action == "backup":
                    backup(args.archive)
                elif args.action == "restore":
                    restore(args.archive)
    except (OSError, ValueError, KeyError, RuntimeError, subprocess.SubprocessError, tarfile.TarError) as err:
        parser.exit(1, f"{err}\n")


if __name__ == "__main__":
    main()
