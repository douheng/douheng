package v1alpha3

import (
	model "kubesphere.io/kubesphere/pkg/models/monitoring"
	mon "kubesphere.io/kubesphere/pkg/simple/client/monitoring"
	"testing"
)

func TestDeviceSummary(t *testing.T) {
	var data model.Metrics
	for key, values := range map[string][]float64{"utilization": {0, 50}, "temperature": {43, 60}, "power_watts": {12}, "memory_used_bytes": {1, 4}, "memory_total_bytes": {2, 8}} {
		m := mon.Metric{MetricName: "device_npu_" + key}
		for i, v := range values {
			m.MetricValues = append(m.MetricValues, mon.MetricValue{Metadata: map[string]string{"node": []string{"a", "b"}[i], "id": "0"}, Series: []mon.Point{{100, v}}})
		}
		data.Results = append(data.Results, m)
	}
	out := deviceSummary(data, "npu", 100, 130, 30)
	p := out.Points[0]
	if len(out.Cards) != 2 || out.Cards[0].ID != "a/NPU/0/" || out.Cards[0].Last || out.Cards[0].Count != 1 || p["utilization"] != 25.0 || p["memory"] != 50.0 || p["temperature"] != 60.0 || p["power"] != nil || out.Points[1]["utilization"] != nil {
		t.Fatalf("%+v", out)
	}
}
