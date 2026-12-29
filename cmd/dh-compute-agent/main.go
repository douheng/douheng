// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

// Read-only node collector. No Kubernetes credentials or network listener.
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	api "k8s.io/kubelet/pkg/apis/podresources/v1"
	"kubesphere.io/kubesphere/pkg/computeagent"
)

var containerID = regexp.MustCompile(`(?:^|/|[-:])([0-9a-f]{64})(?:\.scope)?(?:$|/|\n)`)

func allocations(list *api.ListPodResourcesResponse) []computeagent.Allocation {
	var items []computeagent.Allocation
	for _, p := range list.PodResources {
		for _, c := range p.Containers {
			for _, d := range c.Devices {
				for _, id := range d.DeviceIds {
					a := computeagent.Allocation{Namespace: p.Namespace, Pod: p.Name, Container: c.Name}
					switch {
					case d.ResourceName == "nvidia.com/gpu" && strings.HasPrefix(id, "GPU-"):
						a.UUID = id
					case d.ResourceName == "huawei.com/npu" && npuID.MatchString(id):
						a.DeviceID = id
					default:
						continue
					}
					items = append(items, a)
				}
			}
		}
	}
	return items
}

func processes(data []byte) ([]computeagent.Process, error) {
	reader := csv.NewReader(bytes.NewReader(data))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = 4
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	var items []computeagent.Process
	for _, r := range rows {
		pid, err := strconv.Atoi(r[1])
		if err != nil || pid <= 0 || !strings.HasPrefix(r[0], "GPU-") {
			continue
		}
		item := process(pid, r[2], r[3])
		item.UUID = r[0]
		items = append(items, item)
	}
	return items, nil
}

func process(pid int, name, memory string) computeagent.Process {
	item := computeagent.Process{PID: pid, Name: filepath.Base(strings.Fields(name + " unknown")[0])}
	if m, err := strconv.ParseInt(memory, 10, 64); err == nil && m >= 0 {
		item.MemoryMiB = &m
	}
	data, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if id := containerID.FindSubmatch(data); len(id) > 1 {
		item.ContainerID = string(id[1])
	}
	return item
}

func collect(client api.PodResourcesListerClient) computeagent.Report {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	r := computeagent.Report{At: time.Now().UTC()}
	if list, err := client.List(ctx, &api.ListPodResourcesRequest{}); err == nil {
		r.Kubelet = true
		r.Allocations = allocations(list)
	}
	if os.Getenv("COMPUTE_VENDOR") == "ascend" {
		if data, err := exec.CommandContext(ctx, "npu-smi", "info").Output(); err == nil {
			r.Processes, r.Ascend = ascendProcesses(data)
		}
		return r
	}
	data, err := exec.CommandContext(ctx, "nvidia-smi", "--query-compute-apps=gpu_uuid,pid,process_name,used_gpu_memory", "--format=csv,noheader,nounits").Output()
	if err == nil {
		r.Processes, err = processes(data)
		r.NVIDIA = err == nil
	}
	return r
}

func main() {
	conn, err := grpc.Dial("unix:///var/lib/kubelet/pod-resources/kubelet.sock", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		panic(err)
	}
	defer conn.Close()
	client := api.NewPodResourcesListerClient(conn)
	encoder := json.NewEncoder(os.Stdout)
	for {
		if err := encoder.Encode(collect(client)); err != nil {
			return
		}
		time.Sleep(15 * time.Second)
	}
}
