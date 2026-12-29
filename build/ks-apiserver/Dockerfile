# Modified by PanShu contributors in 2026.
# Copyright 2020 The KubeSphere Authors. All rights reserved.
# Use of this source code is governed by an Apache license
# that can be found in the LICENSE file.

# Build
FROM golang:1.27.3 as build_context

ENV OUTDIR=/out
RUN mkdir -p ${OUTDIR}/usr/local/bin/

WORKDIR /workspace
ADD . /workspace/

RUN make ks-apiserver
RUN mv /workspace/bin/cmd/ks-apiserver ${OUTDIR}/usr/local/bin/

##############
# Final image
#############

FROM alpine:3.16.2

COPY LICENSE NOTICE COPYRIGHT LICENSING.md COMMERCIAL.md THIRD_PARTY_NOTICES.md SUPPLEMENT.md TRADEMARK.md MODIFICATIONS.md /usr/share/doc/douheng/
COPY LICENSES/LicenseRef-PanShu-Community-1.0.txt /usr/share/doc/douheng/LICENSES/
COPY --from=build_context /out/ /

WORKDIR /

EXPOSE 9090
CMD ["sh"]
