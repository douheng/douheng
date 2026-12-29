# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

"""Publish two verified DouHeng extension archives as a single multi-platform tag."""
import argparse
import hashlib
import json
import pathlib
import subprocess
import tempfile


def publish(folder, name, target):
    version = "v0.11.0" if name == "vllm" else "v1.5.0"
    manifests = []
    if "/" not in target or "://" in target or "@" in target or ":" in target.split("/")[-1]:
        raise ValueError("Specify a registry/repository without tag")
    with tempfile.TemporaryDirectory(dir=folder) as work:
        root = pathlib.Path(work)
        blobs = root / "blobs/sha256"
        for arch in ("amd64", "arm64"):
            src = folder / f"douheng-{name}-{version}-linux-{arch}.oci.tar"
            expected = pathlib.Path(str(src) + ".sha256").read_text().split()[0]
            with src.open("rb") as f:
                checksum = hashlib.sha256()
                for chunk in iter(lambda: f.read(1024 * 1024), b""):
                    checksum.update(chunk)
                if checksum.hexdigest() != expected:
                    raise ValueError(f"Checksum mismatch: {src}")
            subprocess.run(["skopeo", "copy",
                            f"oci-archive:{src}:{version}", f"oci:{root}:{arch}"], check=True)
            entries = json.loads((root / "index.json").read_bytes())["manifests"]
            entry, = [x for x in entries if x.get("annotations", {}).get(
                "org.opencontainers.image.ref.name") == arch]
            manifest = json.loads((blobs / entry["digest"].split(":")[1]).read_bytes())
            config = json.loads((blobs / manifest["config"]["digest"].split(":")[1]).read_bytes())
            if (config["os"], config["architecture"]) != ("linux", arch):
                raise ValueError(f"Wrong platform: {src}")
            entry.pop("annotations", None)
            entry["platform"] = {"os": "linux", "architecture": arch}
            manifests.append(entry)
        media = "application/vnd.oci.image.index.v1+json"
        index = json.dumps(dict(schemaVersion=2, mediaType=media, manifests=manifests)).encode()
        digest = hashlib.sha256(index).hexdigest()
        (blobs / digest).write_bytes(index)
        descriptor = dict(mediaType=media, digest="sha256:" + digest, size=len(index),
                          annotations={"org.opencontainers.image.ref.name": version})
        (root / "index.json").write_text(json.dumps(dict(schemaVersion=2, manifests=[descriptor])))
        subprocess.run(["skopeo", "copy", "--all", f"oci:{root}:{version}",
                        f"docker://{target}:{version}"], check=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=pathlib.Path)
    parser.add_argument("name", choices=["code-server", "jupyterlab", "vllm"])
    parser.add_argument("target")
    args = parser.parse_args()
    publish(args.folder, args.name, args.target)
