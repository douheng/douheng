// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package main

import (
	"regexp"
	"strconv"
	"strings"

	"kubesphere.io/kubesphere/pkg/computeagent"
)

var npuID = regexp.MustCompile("^npu-(0|[1-9][0-9]*)$")

// 950DT reports host PID first and container PID last. Only explicit empty
// rows prove that a device has no processes. Fail closed on format changes.
func ascendProcesses(data []byte) ([]computeagent.Process, map[string]bool) {
	var items []computeagent.Process
	seen := map[string]bool{}
	header := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !header {
			header = strings.Contains(line, "NPU ID") && strings.Contains(line, "Process id") && strings.Contains(line, "Process memory(MB)")
			continue
		}
		if line == "" || strings.HasPrefix(line, "+") {
			continue
		}
		if !strings.HasPrefix(line, "|") || !strings.HasSuffix(line, "|") {
			return nil, nil
		}
		row := strings.TrimSpace(strings.Trim(line, "|"))
		const empty = "No running processes found in NPU "
		if strings.HasPrefix(row, empty) {
			id := "npu-" + strings.TrimPrefix(row, empty)
			if !npuID.MatchString(id) {
				return nil, nil
			}
			seen[id] = true
			continue
		}
		fields := strings.Split(row, "|")
		if len(fields) != 5 {
			return nil, nil
		}
		id := "npu-" + strings.TrimSpace(fields[0])
		pid, err := strconv.Atoi(strings.TrimSpace(fields[1]))
		if !npuID.MatchString(id) || err != nil || pid <= 0 {
			return nil, nil
		}
		item := process(pid, strings.TrimSpace(fields[2]), strings.TrimSpace(fields[3]))
		item.DeviceID = id
		items = append(items, item)
		seen[id] = true
	}
	return items, seen
}
