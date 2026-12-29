# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

"""Download pinned Linux AMD64/ARM64 development images as individual OCI archives."""
import concurrent.futures
import hashlib
import json
import pathlib
import argparse
import tarfile
import os
import time

import requests

images = {
    "jupyterlab": ("quay.io", "jupyter/minimal-notebook", "sha256:d65a4aef5c169c199e91232b47932c283fda2dc56ba157967def4d05f7b4e408"),
    "code-server": ("ghcr.io", "coder/code-server", "sha256:80a8e4e472be2feb0f90724b564ddf81ff38fdc482aab4fb887ef53413891f95"),
}
arm64 = {
    "jupyterlab": "sha256:9ccac66354025a106a4863b4d94ef6e4fd7b261fa94625863aa33bb538597e2e",
    "code-server": "sha256:da6b33d8e090949cf1e9660fcb0702d59b5cbc1c310ea6cde5a256be3b8c8130",
}
accept = ", ".join(["application/vnd.oci.image." + x + ".v1+json" for x in ("index", "manifest")] +
                   ["application/vnd.docker.distribution.manifest" + s + ".v2+json" for s in (".list", "")])


def sha(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def package(name, out, arch="amd64", metadata_only=False):
    host, repo, tag = images[name]
    if arch == "arm64":
        tag = arm64[name]
    base = f"https://{host}/v2/{repo}/"
    headers = {"Accept": accept}
    if host == "ghcr.io":
        token = requests.get("https://ghcr.io/token", params={"service": host, "scope": f"repository:{repo}:pull"}, timeout=30)
        token.raise_for_status()
        headers["Authorization"] = "Bearer " + token.json()["token"]

    def get(path, stream=False, extra=None):
        r = requests.get(base + path, headers={**headers, **(extra or {})}, timeout=90, stream=stream)
        if not r.ok:
            r.close()
            raise RuntimeError(f"{host} {path} HTTP {r.status_code}")
        return r

    raw = get("manifests/" + tag).content
    obj = json.loads(raw)
    if sha(raw) != tag:
        raise ValueError("image digest mismatch")
    if "manifests" in obj:
        digest = next(x["digest"] for x in obj["manifests"] if x["platform"]["os"] == "linux" and x["platform"]["architecture"] == arch)
        raw = get("manifests/" + digest).content
        if sha(raw) != digest:
            raise ValueError("manifest checksum mismatch")
        obj = json.loads(raw)
    print(name, sha(raw), sum(x["size"] for x in obj["layers"]), flush=True)
    root = out / (".cache-" + name + "-" + tag[-12:])
    blobs = root / "blobs" / "sha256"
    blobs.mkdir(parents=True, exist_ok=True)
    workers = int(os.environ.get("STUDIO_THREADS","8"))
    def piece(job):
        digest, start, end, size = job
        dest = blobs / (digest[7:] + "." + str(start))
        if dest.exists() and dest.stat().st_size == end-start+1:
            return dest
        for attempt in range(6):
            try:
                with get("blobs/" + digest, True, {"Range": f"bytes={start}-{end}"}) as response:
                    if response.headers.get("Content-Range") != f"bytes {start}-{end}/{size}":
                        raise ValueError("unexpected range")
                    dest.write_bytes(response.content)
                    if dest.stat().st_size == end - start + 1:
                        return dest
            except (ValueError, RuntimeError, requests.RequestException):
                time.sleep(attempt + 1)
        raise RuntimeError(f"failed range {name} {start}")
    def fetch(x):
        digest = x["digest"]
        if not digest.startswith("sha256:") or len(bytes.fromhex(digest[7:])) != 32:
            raise ValueError("invalid digest")
        file = blobs / digest[7:]
        if file.exists() and file.stat().st_size == x["size"]:
            with file.open("rb") as f:
                if "sha256:" + hashlib.file_digest(f,"sha256").hexdigest() == digest:
                    return file
        size = x["size"]
        stride = 1024 * 1024
        if size > stride:
            jobs = [(digest, pos, min(pos+stride,size)-1, size) for pos in range(0,size,stride)]
            parts = list(chunks.map(piece, jobs))
            with file.open("wb") as f:
                for part in parts:
                    f.write(part.read_bytes())
                    part.unlink()
            with file.open("rb") as f:
                if "sha256:" + hashlib.file_digest(f, "sha256").hexdigest() != digest:
                    raise ValueError("bad blob")
            print(name, size, flush=True)
            return file
        for i in range(4):
            try:
                h = hashlib.sha256()
                with get("blobs/" + digest, True) as r, file.open("wb") as f:
                    for buf in r.iter_content(1024 * 512):
                        h.update(buf)
                        f.write(buf)
                if "sha256:" + h.hexdigest() != digest or file.stat().st_size != x["size"]:
                    raise ValueError("blob checksum mismatch")
                return file
            except (requests.RequestException, RuntimeError, ValueError):
                if i == 3:
                    raise RuntimeError("failed blob " + digest) from None
                time.sleep(2 ** i)
    with concurrent.futures.ThreadPoolExecutor(workers) as chunks:
        cfg = json.loads(fetch(obj["config"]).read_bytes())
    print(name, cfg["architecture"], cfg["config"].get("User"), cfg["config"].get("Entrypoint"), flush=True)
    if (cfg["os"], cfg["architecture"]) != ("linux", arch):
        raise ValueError("unexpected platform")
    if metadata_only:
        return
    with concurrent.futures.ThreadPoolExecutor(workers) as chunks:
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            list(pool.map(fetch, obj["layers"]))
    obj["mediaType"] = "application/vnd.oci.image.manifest.v1+json"
    obj["config"]["mediaType"] = "application/vnd.oci.image.config.v1+json"
    for x in obj["layers"]:
        if x["mediaType"] == "application/vnd.docker.image.rootfs.diff.tar.gzip":
            x["mediaType"] = "application/vnd.oci.image.layer.v1.tar+gzip"
    data = json.dumps(obj, separators=(",", ":")).encode()
    (blobs / sha(data)[7:]).write_bytes(data)
    ref = dict(platform=dict(os="linux", architecture=arch), mediaType=obj["mediaType"], digest=sha(data), size=len(data),
               annotations={"org.opencontainers.image.ref.name": "v1.5.0"})
    (root / "index.json").write_text(json.dumps(dict(schemaVersion=2, manifests=[ref])))
    (root / "oci-layout").write_text('{"imageLayoutVersion":"1.0.0"}')
    dest = out / f"douheng-{name}-v1.5.0-linux-{arch}.oci.tar"
    with tarfile.open(str(dest) + ".part", "w") as t:
        for f in [root/"index.json",root/"oci-layout",blobs / sha(data)[7:]]+[blobs / x["digest"][7:] for x in [obj["config"]]+obj["layers"]]:
            t.add(f, f.relative_to(root).as_posix())
    pathlib.Path(str(dest) + ".part").replace(dest)
    with dest.open("rb") as f:
        checksum = hashlib.file_digest(f, "sha256").hexdigest()
    pathlib.Path(str(dest) + ".sha256").write_bytes(f"{checksum}  {dest.name}\n".encode())
    print(dest, checksum, flush=True)

if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("output", type=pathlib.Path)
    parser.add_argument("tools", nargs="*")
    parser.add_argument("--arch", choices=("amd64", "arm64", "all"), default="amd64")
    parser.add_argument("--metadata-only", action="store_true")
    args = parser.parse_intermixed_args()
    if not set(args.tools).issubset(images):
        parser.error("expected jupyterlab or code-server")
    args.output.mkdir(parents=True, exist_ok=True)
    for arch in (["amd64", "arm64"] if args.arch == "all" else [args.arch]):
        with concurrent.futures.ThreadPoolExecutor(2) as executor:
            list(executor.map(lambda n: package(n, args.output, arch, args.metadata_only),
                              dict.fromkeys(args.tools) or images))
