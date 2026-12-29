#!/bin/sh
# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

# Run from the directory containing the archive and its checksum.
set -eu
case "${ARCH:-$(uname -m)}" in
  amd64|x86_64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) echo "Specify ARCH=amd64 or ARCH=arm64" >&2; exit 2 ;;
esac
archive=douheng-vllm-v0.11.0-linux-${arch}.oci.tar
target=${1:?provide a registry/repository without tag, e.g. registry.example.com/ai/vllm-openai}
case "$target" in
  *://*|*@*|*/*:*|*/) echo "Use registry[:port]/project/repo without tag" >&2; exit 2 ;;
  */*) ;;
  *) exit 2 ;;
esac
sha256sum -c "$archive.sha256"
skopeo copy "oci-archive:$archive:v0.11.0" "docker://$target:v0.11.0"
echo "ai_vllm_image=$target:v0.11.0"
