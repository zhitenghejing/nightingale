#!/usr/bin/env python3
"""Build one pinned Categraf for managed SNMP and Linux SSH collection."""
import argparse
import os
from pathlib import Path
import subprocess
import tempfile

PIN = "3af14ebe568108c22ea7ee78d1c64becd03f1076"
ROOT = Path(__file__).resolve().parents[1]

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True, help="existing official Categraf git clone containing the pinned commit")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--test", action="store_true", help="test the SSH plugin and verify both protocols in one process")
    args = parser.parse_args()
    source = args.source.resolve()
    resolved = subprocess.check_output(["git", "-C", str(source), "rev-parse", "v0.5.18^{commit}"], text=True).strip()
    if resolved != PIN:
        raise RuntimeError("unexpected v0.5.18 source identity")
    args.output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="n9e-collection-categraf-") as directory:
        archive = subprocess.Popen(["git", "-C", str(source), "archive", PIN], stdout=subprocess.PIPE)
        subprocess.run(["tar", "-x", "-C", directory], stdin=archive.stdout, check=True)
        archive.stdout.close()
        if archive.wait():
            raise RuntimeError("source archive failed")
        for patch in ("v0.5.18-provider-redaction.patch", "v0.5.18-linux-ssh.patch"):
            subprocess.run(["git", "apply", str(ROOT / "third_party/categraf" / patch)],
                           cwd=directory, check=True)
        tags = "no_logs no_prometheus no_traces"
        if args.test:
            subprocess.run(["go", "test", "-tags", tags, "./inputs/linux_ssh"], cwd=directory, check=True)
        # Only replace a working collector after the candidate passes its checks.
        with tempfile.TemporaryDirectory(dir=args.output.parent) as staging:
            binary = Path(staging).resolve() / "categraf"
            subprocess.run(["go", "build", "-buildvcs=false", "-tags", tags, "-ldflags",
                            "-s -w -X flashcat.cloud/categraf/config.Version=v0.5.18-" + PIN + "-provider-redact1-linux-ssh4",
                            "-o", str(binary), "."], cwd=directory, check=True)
            if args.test:
                subprocess.run(["go", "test", "./pkg/collection", "-run", "^TestCategrafLinuxSSH$", "-count=1"],
                               env={**os.environ, "N9E_TEST_CATEGRAF_BINARY": str(binary)}, cwd=ROOT, check=True)
            binary.replace(args.output)

if __name__ == "__main__":
    main()
