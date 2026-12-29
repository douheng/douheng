package native

import (
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	metrics "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"testing"
	"time"
)

func TestTrendRetention(t *testing.T) {
	var h timeline
	for i := int64(0); i < 2000; i++ {
		h.appendPoint(point{Time: i * 60})
	}
	if len(h.Points) != 1440 {
		t.Fatal(len(h.Points))
	}
	now := time.Now()
	n := core.Node{ObjectMeta: meta.ObjectMeta{Name: "n"}, Status: core.NodeStatus{Allocatable: core.ResourceList{core.ResourceCPU: resource.MustParse("4"), core.ResourceMemory: resource.MustParse("2Gi")}}}
	m := metrics.NodeMetrics{ObjectMeta: n.ObjectMeta, Timestamp: meta.NewTime(now), Usage: core.ResourceList{core.ResourceCPU: resource.MustParse("200m"), core.ResourceMemory: resource.MustParse("512Mi")}}
	a := aggregate(now, []core.Node{n}, []metrics.NodeMetrics{m, m})
	if a.Nodes != 1 || a.CPU != 500 || a.RAM != 2500 {
		t.Fatal(a)
	}
	if aggregate(now.Add(time.Hour), []core.Node{n}, []metrics.NodeMetrics{m}).Nodes != 0 {
		t.Fatal("stale")
	}
}
func TestNativeAlarms(t *testing.T) {
	h := timeline{Policy: policy{true, 80, 85, 2}}
	add := func(at, v int64, n int) { h.appendPoint(point{Time: at, CPU: v, Nodes: n, Total: 1}); h.evaluate() }
	add(60, 8000, 1)
	add(180, 8500, 1)
	if len(h.Events) != 0 {
		t.Fatal("gap")
	}
	add(240, 8600, 1)
	add(300, 8800, 1)
	add(360, 0, 0)
	add(420, 0, 0)
	if len(h.Events) != 2 || h.Events[0].Kind != "missing" || h.Events[1].End != 0 {
		t.Fatal(h.Events)
	}
	add(480, 300, 1)
	if h.Events[0].End != 480 || h.Events[1].End != 480 {
		t.Fatal(h.Events)
	}
}
