# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

"""Build the optional linux/amd64 or linux/arm64 engine OCI archive without Docker."""
import argparse, concurrent.futures, hashlib, json, os, pathlib, tarfile, time
import requests

DIGEST = 'sha256:d8d39b59e909d2378ac4feeb191f7e7b6f1342477dc66b7c47cec89e9985ad8a'
DIGESTS = {'amd64': DIGEST, 'arm64': 'sha256:6755b858d1dd7098b48c4239c0c13533a9ebf2887ce4e3ae8b73dc6ab546c6e0'}
TAG = 'v0.11.0'


def sha(path):
    with path.open('rb') as f:
        return 'sha256:' + hashlib.file_digest(f, 'sha256').hexdigest()


def layout(root, manifest, arch='amd64'):
    # Keep the publisher's layer and config digests. OCI transports require
    # OCI media types for both the index descriptor and its manifest.
    if sha(manifest) != DIGESTS[arch]:
        raise ValueError('invalid source manifest')
    m = json.loads(manifest.read_bytes())
    m['mediaType'] = 'application/vnd.oci.image.manifest.v1+json'
    m['config']['mediaType'] = 'application/vnd.oci.image.config.v1+json'
    for layer in m['layers']:
        if layer['mediaType'] != 'application/vnd.docker.image.rootfs.diff.tar.gzip':
            raise ValueError(layer['mediaType'])
        layer['mediaType'] = 'application/vnd.oci.image.layer.v1.tar+gzip'
    raw = json.dumps(m, sort_keys=True, separators=(',', ':')).encode()
    key = hashlib.sha256(raw).hexdigest()
    dest = manifest.parent / key
    dest.write_bytes(raw)
    desc = {'digest': 'sha256:' + key, 'mediaType': m['mediaType'], 'size': len(raw),
            'platform': {'os': 'linux', 'architecture': arch},
            'annotations': {'org.opencontainers.image.ref.name': TAG}}
    (root/'index.json').write_text(json.dumps({'schemaVersion': 2, 'manifests': [desc]}))
    (root/'oci-layout').write_text('{"imageLayoutVersion":"1.0.0"}')
    return dest


def normalized(info):
    info.mtime = info.uid = info.gid = 0
    info.uname = info.gname = ''
    info.mode = 0o644
    return info


def build(out, registry, arch='amd64', metadata_only=False):
    base = registry.rstrip('/') + '/v2/vllm/vllm-openai/'
    out.mkdir(parents=True, exist_ok=True)
    root = out / ('.vllm-cache' if arch == 'amd64' else '.vllm-cache-' + arch)
    blobs = root / 'blobs' / 'sha256'
    blobs.mkdir(parents=True, exist_ok=True)

    def part(args):
        key, start, end, size = args
        file = blobs / (key.split(':')[1] + '.' + str(start))
        if file.exists() and file.stat().st_size == end-start+1:
            return file
        for attempt in range(12):
            try:
                with requests.get(base + 'blobs/' + key, headers={'Range': f'bytes={start}-{end}'},
                                  timeout=(15, 45), stream=True) as r:
                    if r.status_code != 206 or r.headers.get('Content-Range') != f'bytes {start}-{end}/{size}':
                        raise ValueError(str(r.status_code))
                    with file.open('wb') as out_file:
                        for chunk in r.iter_content(256*1024):
                            out_file.write(chunk)
                    if file.stat().st_size == end-start+1:
                        return file
            except (requests.RequestException, ValueError):
                time.sleep(attempt+1)
        raise IOError(str(file))

    def fetch(desc):
        key = desc['digest']
        dest = blobs / key.split(':')[1]
        if dest.exists() and sha(dest) == key:
            return dest
        url = base + ('manifests/' if key == DIGESTS[arch] else 'blobs/') + key
        tmp = dest.with_suffix('.part')
        size = desc.get('size', 0)
        if size > 32*1024**2:
            stride = 8*1024**2
            jobs = [(key, k, min(k+stride, size)-1, size) for k in range(0, size, stride)]
            pieces = list(ranges.map(part, jobs))
            with tmp.open('wb') as f:
                for piece in pieces:
                    f.write(piece.read_bytes())
            if sha(tmp) != key:
                for piece in pieces:
                    piece.unlink()
                tmp.unlink()
                raise ValueError('digest mismatch: '+key)
            tmp.replace(dest)
            for piece in pieces:
                piece.unlink()
            print(key, size, flush=True)
            return dest
        for n in range(10):
            try:
                pos = tmp.stat().st_size if tmp.exists() else 0
                with requests.get(url, headers={'Range': 'bytes=%s-' % pos} if pos else {},
                                  timeout=(20, 90), stream=True) as r:
                    if r.status_code == 416:
                        tmp.unlink(missing_ok=True)
                    r.raise_for_status()
                    with tmp.open('ab' if r.status_code == 206 else 'wb') as f:
                        for chunk in r.iter_content(1024 * 1024):
                            f.write(chunk)
                if sha(tmp) != key:
                    if tmp.stat().st_size >= desc.get('size', 0):
                        tmp.unlink()
                    raise ValueError('invalid digest')
                tmp.replace(dest)
                print(key, dest.stat().st_size, flush=True)
                return dest
            except (requests.RequestException, ValueError) as e:
                print(key, type(e).__name__, n, flush=True)
                if n == 9:
                    raise
                time.sleep(n+1)

    manifest = fetch({'digest': DIGESTS[arch]})
    m = json.loads(manifest.read_bytes())
    config_file = fetch(m['config'])
    config = json.loads(config_file.read_bytes())
    if (config['os'], config['architecture']) != ('linux', arch):
        raise ValueError('unsupported platform')
    print(TAG, arch, DIGESTS[arch], flush=True)
    if metadata_only:
        return
    with concurrent.futures.ThreadPoolExecutor(24) as ranges, concurrent.futures.ThreadPoolExecutor(5) as pool:
        files = list(pool.map(fetch, [m['config']] + m['layers']))
    manifest = layout(root, manifest, arch)
    archive = out / ('douheng-vllm-' + TAG + '-linux-' + arch + '.oci.tar')
    tmp = archive.with_suffix('.part')
    with tarfile.open(tmp, 'w') as tar:
        for path in dict.fromkeys([root/'oci-layout', root/'index.json', manifest] + files):
            tar.add(path, arcname=path.relative_to(root).as_posix(), filter=normalized)
    os.replace(tmp, archive)
    archive.with_suffix('.tar.sha256').write_bytes((sha(archive)[7:] + '  ' + archive.name + '\n').encode())
    print(archive)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('output', type=pathlib.Path)
    parser.add_argument('--registry', default='https://mirror.gcr.io')
    parser.add_argument('--arch', choices=('amd64','arm64','all'), default='amd64')
    parser.add_argument('--metadata-only', action='store_true')
    args = parser.parse_args()
    for arch in (['amd64','arm64'] if args.arch == 'all' else [args.arch]):
        build(args.output, args.registry, arch, args.metadata_only)
