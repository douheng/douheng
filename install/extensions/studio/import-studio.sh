#!/bin/sh
# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

set -eu
case "${ARCH:-$(uname -m)}" in
  amd64|x86_64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "Specify ARCH=amd64 or ARCH=arm64" >&2; exit 2 ;;
esac
cd "$(dirname "$0")"
registry=${1:?Usage: import-studio.sh registry.example.com/ai [jupyterlab|code-server ...]}
shift
if [ "$#" -eq 0 ]; then set -- jupyterlab code-server; fi
for name in "$@"; do
  case "$name" in
    jupyterlab|code-server) ;;
    *) echo "Unsupported component: $name" >&2; exit 2 ;;
  esac
  archive="douheng-$name-v1.5.0-linux-${arch}.oci.tar"
  sha256sum -c "$archive.sha256"
  skopeo copy "oci-archive:$archive:v1.5.0" "docker://${registry%/}/$name:v1.5.0"
done
