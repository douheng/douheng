# DouHeng · Kubernetes and AI infrastructure

[简体中文](README.md) · [Installation guide](https://docs.douheng.cn/docs/v1.0/start.html) · [Download center](https://douheng.cn/download/) · [Issues](https://github.com/douheng/douheng/issues)

Manage Kubernetes clusters, identify pods using NVIDIA GPUs or Ascend NPUs, and deploy inference services from model storage. This repository contains the API, controllers and compute agent.

![Inference walkthrough](docs/images/inference.gif)

![Architecture](docs/images/architecture-en.svg)

## Install or connect

| Linux | Kubernetes | KT + DouHeng v1.0.0 | SHA-256 |
| --- | --- | --- | --- |
| Linux AMD64 | v1.36.8 | [Xunlei · sqsf](https://pan.xunlei.com/s/VPA5GbU1sPDZ27cmDMnHt99rA1?pwd=sqsf) | [SHA256SUMS](downloads/amd64/SHA256SUMS) |
| Linux ARM64 | v1.38.0 | [Xunlei · schm](https://pan.xunlei.com/s/VPA5fnxgh9JFoUeO25_f8r_8A1?pwd=schm) | [SHA256SUMS](downloads/arm64/SHA256SUMS) |


Run `uname -m` on the Linux installer host. Save the checksum file as `SHA256SUMS` next to the two archives. Verify both files before extracting only KT. For x86_64 replace the archive below with `kt-amd64.tar.gz`.

```sh
sha256sum -c SHA256SUMS && tar -xzf kt-arm64.tar.gz
```

After successful extraction, run `./kt web --bind 127.0.0.1 --port 9680` as root. Open http://127.0.0.1:9680 on that host or use an SSH tunnel. Choose a new cluster or confirm the active Kubernetes context before installing on an existing cluster. Close KT Web after installation and change the initial administrator password.

The ARM64 bundle includes KT 4.0.0, Prometheus and Alertmanager. Image platforms and artifact detection were checked. A full installation on ARM hardware is pending.

## Verify and contribute

Check `kubectl get nodes` and `kubectl -n douheng-system get deploy,pods,pvc`. For inference, confirm a ready replica and test a request. For development, run the following from this repository.

```sh
go test -mod=vendor ./pkg/computeagent/...
```

[Version notes](VERSIONS.md) · [Roadmap](ROADMAP.md) · [Contributing](CONTRIBUTING.md)

DouHeng builds on KubeSphere 3.4.1. KT builds on KubeKey. Review the terms for each component before redistribution.

[License](LICENSE) · [Component terms](LICENSING.md) · [Third-party notices](THIRD_PARTY_NOTICES.md)
