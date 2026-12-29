FROM golang:1.26.2 AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY vendor/ vendor/
COPY pkg/computeagent/ pkg/computeagent/
COPY cmd/dh-compute-agent/ cmd/dh-compute-agent/
RUN CGO_ENABLED=0 go build -mod=vendor -trimpath -o /agent ./cmd/dh-compute-agent
FROM ubuntu:22.04
COPY LICENSE NOTICE COPYRIGHT LICENSING.md COMMERCIAL.md THIRD_PARTY_NOTICES.md SUPPLEMENT.md TRADEMARK.md MODIFICATIONS.md /usr/share/doc/douheng/
COPY LICENSES/LicenseRef-PanShu-Community-1.0.txt /usr/share/doc/douheng/LICENSES/
COPY --from=build /agent /usr/local/bin/agent
ENTRYPOINT ["/usr/local/bin/agent"]
