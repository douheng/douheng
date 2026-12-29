# Copyright (c) 2026 PanShu author (gjing1st)
# SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
# Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

"""Generate dh-installer spec fields for already imported offline extensions."""
import argparse
import json
import re


def catalog(repo, arch, tools, ascend_tag=None):
    result = {"runtimes": [], "profiles": [], "proxy": False}
    spec = {"ai_studio_catalog": result}
    for tool in dict.fromkeys(tools):
        if tool == "vllm-ascend":
            if arch != "arm64" or not ascend_tag or not re.fullmatch(r"[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}", ascend_tag):
                raise ValueError("Select arm64 and specify --ascend-tag for the verified 950DT image")
            image = repo + "/vllm-ascend:" + ascend_tag
            result["runtimes"].append(dict(id="vllm-ascend", tool="vllm", image=image, arch=arch,
                                           device="npu", framework="vLLM Ascend"))
            spec.setdefault("ai_vllm_image", image)
            continue
        engine = tool == "vllm"
        image = repo + ("/vllm-openai:v0.11.0" if engine else "/" + tool + ":v1.5.0")
        result["runtimes"].append(dict(id=tool, tool=tool, image=image, arch=arch,
                                       device="gpu" if engine else "cpu",
                                       framework="vLLM" if engine else "CPU"))
        if engine:
            spec["ai_vllm_image"] = image
        else:
            title = "JupyterLab" if tool == "jupyterlab" else "VS Code Web"
            result["profiles"].append(dict(id=tool, title=title, runtime=tool,
                                           enabled=True, cpu=2, memory=4, cards=0,
                                           hours=8, size=20))
    return spec


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("repo")
    parser.add_argument("--arch", required=True, choices=["arm64", "amd64", "multi"])
    parser.add_argument("--tools", required=True, nargs="+",
                        choices=["jupyterlab", "code-server", "vllm", "vllm-ascend"])
    parser.add_argument("--ascend-tag")
    args = parser.parse_args()
    repo = args.repo.rstrip("/")
    if not re.fullmatch(r"[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+", repo):
        parser.error("Use registry[:port]/project, without credentials or protocol")
    for key, value in catalog(repo, args.arch, args.tools, args.ascend_tag).items():
        print("  " + key + ": " + json.dumps(value))
