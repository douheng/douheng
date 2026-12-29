# PanShu Core 第三方来源

本项目基于 [KubeSphere](https://github.com/kubesphere/kubesphere) 修改。原项目代码适用 Apache License 2.0，具体文件另有许可的按其原文执行。原作者的声明保留在相关文件中。上游项目未因此为本发行版提供担保或背书。

## Go 及运行时组件

核对 [go.mod](go.mod)、[vendor/modules.txt](vendor/modules.txt)、[LICENSES](LICENSES) 及 vendor 子目录的许可文件。标准镜像在 /usr/share/doc/panshu/third-party/ 下保留 vendor 内的许可和归属文件。构建脚本另行下载 ingress-nginx Chart。发布前应按实际二进制、Chart 和基础镜像补齐第三方声明，不能只依赖 Go 模块清单。

本文件是来源索引。发布者需按实际分发物附上各组件要求的许可全文、声明和对应源码或获取方式。依赖清单本身不能替代这些材料。
