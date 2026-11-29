#!/usr/bin/env python3
"""Roll out one signed release to already provisioned gateways."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import re
import shlex
import subprocess
from urllib.parse import urlparse


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("hosts", type=Path, help="one [user@]hostname per line, in rollout order")
    parser.add_argument("bundle")
    parser.add_argument("signature")
    parser.add_argument("--batch-size", type=int, default=2)
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args()
    hosts = [line.strip() for line in args.hosts.read_text().splitlines()
             if line.strip() and not line.lstrip().startswith("#")]
    if not hosts or len(hosts) != len(set(hosts)) or not 1 <= args.batch_size <= 20:
        parser.error("provide unique hosts and a batch size from 1 to 20")
    if any(not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_@.\-]*", host) for host in hosts):
        parser.error("invalid SSH host")
    if any(urlparse(value).scheme != "https" for value in (args.bundle, args.signature)):
        parser.error("bundle and signature must be HTTPS URLs")
    remote = shlex.join(("sudo", "-n", "/usr/local/sbin/maien-gatewayctl", "upgrade", args.bundle, args.signature))

    def deploy(host):
        cmd = ["ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
               "-o", "ConnectTimeout=10", host, remote]
        if args.dry_run:
            print(shlex.join(cmd))
            return True
        try:
            return subprocess.run(cmd, timeout=600).returncode == 0
        except (OSError, subprocess.TimeoutExpired):
            return False

    with ThreadPoolExecutor(max_workers=args.batch_size) as pool:
        for offset in range(0, len(hosts), args.batch_size):
            batch = hosts[offset:offset + args.batch_size]
            failed = [host for host, success in zip(batch, pool.map(deploy, batch)) if not success]
            if failed:
                parser.exit(1, "Rollout stopped after failures: " + ", ".join(failed) + "\n")


if __name__ == "__main__":
    main()
