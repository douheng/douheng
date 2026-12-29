/*
Copyright 2019 The KubeSphere Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package prometheus

import (
	"strings"
	"testing"

	"github.com/prometheus/prometheus/promql/parser"
	"kubesphere.io/kubesphere/pkg/simple/client/monitoring"
)

func TestAcceleratorMemoryQueries(t *testing.T) {
	if _, err := parser.ParseExpr(npuInventoryQuery); err != nil {
		t.Fatal(err)
	}
	for _, metric := range []string{
		"device_gpu_memory_used_bytes",
		"device_gpu_memory_total_bytes",
		"device_gpu_utilization",
		"device_gpu_temperature",
		"device_gpu_xid", "device_gpu_ecc",
		"device_gpu_power_watts",
		"device_npu_memory_used_bytes",
		"device_npu_memory_total_bytes",
		"device_npu_process_count",
		"device_npu_utilization",
		"device_npu_temperature",
		"device_npu_power_watts",
		"node_gpu_memory_used_bytes", "node_gpu_memory_total_bytes",
		"node_npu_memory_used_bytes", "node_npu_memory_total_bytes",
	} {
		t.Run(metric, func(t *testing.T) {
			expr := makeExpr(metric, monitoring.QueryOptions{Level: monitoring.LevelNode, NodeName: "node1"})
			if !strings.Contains(expr, `node="node1"`) {
				t.Fatalf("node filter was lost: %s", expr)
			}
			if _, err := parser.ParseExpr(expr); err != nil {
				t.Fatalf("parse PromQL: %v", err)
			}
		})
	}
}

func TestGPUModelQuery(t *testing.T) {
	expr := makeExpr("node_gpu_model_info", monitoring.QueryOptions{
		Level: monitoring.LevelNode, ResourceFilter: "node1|node2",
	})
	parsed, err := parser.ParseExpr(expr)
	if err != nil {
		t.Fatalf("parse PromQL: %v", err)
	}
	group, ok := parsed.(*parser.AggregateExpr)
	if !ok || group.Op != parser.GROUP || strings.Join(group.Grouping, ",") != "node,modelName" {
		t.Fatalf("expected one sample per node and GPU model, got %s", expr)
	}
	for _, matcher := range []string{`node=~"node1|node2"`, `node!=""`, `modelName!=""`} {
		if !strings.Contains(expr, matcher) {
			t.Errorf("missing matcher %s in %s", matcher, expr)
		}
	}
}

func TestDCGMXIDNames(t *testing.T) {
	expr := makeExpr("device_gpu_xid", monitoring.QueryOptions{Level: monitoring.LevelNode, ResourceFilter: "qujing4"})
	parsed, err := parser.ParseExpr(expr)
	if err != nil {
		t.Fatal(err)
	}
	checked := false
	parser.Inspect(parsed, func(n parser.Node, _ []parser.Node) error {
		if v, ok := n.(*parser.VectorSelector); ok {
			for _, m := range v.LabelMatchers {
				if m.Name == "__name__" {
					checked = true
					if !m.Matches("DCGM_FI_DEV_XID_ERROR") || !m.Matches("DCGM_FI_DEV_XID_ERRORS") || m.Matches("DCGM_FI_DEV_XID_ERRORS_TOTAL") {
						t.Error(expr)
					}
				}
			}
		}
		return nil
	})
	if !checked {
		t.Fatal(expr)
	}
}
