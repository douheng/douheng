#!/bin/sh
# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

# Package an operator-validated Linux/ARM64 image, or import it on an offline host.
set -eu
action=${1:?use pack or import}
image=${2:?use docker://registry/repository:tag or local transport}
tag=${3:?use a release tag}
case "$tag" in [.-]*|*[!A-Za-z0-9_.-]*) echo "Invalid tag" >&2; exit 2;; esac
archive="douheng-vllm-ascend-$tag-linux-arm64.oci.tar"
verify() {
  platform=$(skopeo inspect --format '{{.Os}}/{{.Architecture}}' "$1")
  [ "$platform" = linux/arm64 ] || { echo "Expected linux/arm64, got $platform" >&2; exit 1; }
}
case "$action" in
  pack)
    tmp="$archive.part.$$"
    trap 'rm -f "$tmp"' EXIT
    skopeo --override-os linux --override-arch arm64 copy "$image" "oci-archive:$tmp:$tag"
    verify "oci-archive:$tmp:$tag"
    mv "$tmp" "$archive"
    sha256sum "$archive" > "$archive.sha256"
    ;;
  import)
    case "$image" in docker://*/vllm-ascend:"$tag") ;; *) echo "Expected docker://registry/project/vllm-ascend:$tag" >&2; exit 2;; esac
    [ "$(sha256sum "$archive")" = "$(cat "$archive.sha256")" ] || { echo "Checksum mismatch" >&2; exit 1; }
    verify "oci-archive:$archive:$tag"
    skopeo copy "oci-archive:$archive:$tag" "$image"
    ;;
  *) echo "Use pack or import" >&2; exit 2;;
esac
