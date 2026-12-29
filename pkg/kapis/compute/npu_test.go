package compute

import (
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"kubesphere.io/kubesphere/pkg/computeagent"
)

func TestNPUExporterOwnership(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var pods []*v1.Pod
	var rows model.Vector
	for n := 0; n < 16; n++ {
		node := fmt.Sprintf("node-%d", n)
		cid := fmt.Sprintf("%064x", n)
		p := &v1.Pod{ObjectMeta: meta.ObjectMeta{Name: "task-" + node, Namespace: "dev"}, Spec: v1.PodSpec{NodeName: node}, Status: v1.PodStatus{Phase: v1.PodRunning, ContainerStatuses: []v1.ContainerStatus{{Name: "worker", ContainerID: "containerd://" + cid, State: v1.ContainerState{Running: &v1.ContainerStateRunning{}}}}}}
		pods = append(pods, p)
		for i := 0; i < 8; i++ {
			card := model.LabelValue(fmt.Sprint(i))
			ts := model.SampleValue(now.Unix())
			rows = append(rows, &model.Sample{Value: ts, Metric: model.Metric{"dh_metric": "npu_container_info", "node": model.LabelValue(node), "npuID": card, "exported_namespace": "dev", "namespace": "monitoring", "pod": "exporter", "pod_name": model.LabelValue(p.Name), "container_name": "worker", "containerID": model.LabelValue(cid)}},
				&model.Sample{Value: ts, Metric: model.Metric{"dh_metric": "npu_chip_info_serial_number", "node": model.LabelValue(node), "id": card, "serial_number": model.LabelValue(fmt.Sprintf("SN%d", n*8+i))}})
		}
	}
	serials := map[string]bool{}
	for _, p := range pods {
		var r computeagent.Report
		mergeNPU(p.Spec.NodeName, pods, &r, rows, now)
		if len(r.Allocations) != 8 || r.Kubelet {
			t.Fatal(r)
		}
		for _, a := range r.Allocations {
			c := r.NPU[a.DeviceID]
			if a.Pod != p.Name || !c.Verified || c.Serial == "" || serials[c.Serial] {
				t.Fatal(a, c)
			}
			serials[c.Serial] = true
		}
	}
	check := func(r computeagent.Report, at time.Time) {
		t.Helper()
		mergeNPU("node-0", pods, &r, rows[:2], at)
		if len(r.Allocations) != 0 || r.NPU["npu-0"].Verified {
			t.Fatal(r)
		}
	}
	check(computeagent.Report{}, now.Add(91*time.Second))
	check(computeagent.Report{Kubelet: true, Allocations: []computeagent.Allocation{{DeviceID: "npu-0", Pod: "other"}}}, now)
	pods[0].Annotations = map[string]string{"huawei.com/kltDev": "npu-2"}
	check(computeagent.Report{}, now)
	pods[0].Annotations = nil
	rows[0].Metric["containerID"] = "stale"
	check(computeagent.Report{}, now)
}
