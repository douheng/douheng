package v1alpha3

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/emicklei/go-restful/v3"
	model "kubesphere.io/kubesphere/pkg/models/monitoring"
	"kubesphere.io/kubesphere/pkg/simple/client/monitoring"
)

type deviceQueryRecorder struct {
	model.MonitoringOperator
	metrics []string
	node    string
	step    time.Duration
}

func (r *deviceQueryRecorder) GetNamedMetrics(names []string, _ time.Time, opt monitoring.QueryOption) model.Metrics {
	r.metrics = names
	r.node = opt.(monitoring.NodeOption).NodeName
	return model.Metrics{}
}

func (r *deviceQueryRecorder) GetNamedMetricsOverTime(names []string, start, _ time.Time, step time.Duration, opt monitoring.QueryOption) model.Metrics {
	r.step = step
	return r.GetNamedMetrics(names, start, opt)
}

func TestDeviceMetricsView(t *testing.T) {
	recorder := &deviceQueryRecorder{}
	h := handler{mo: recorder}
	ws := new(restful.WebService)
	ws.Path("/nodes").Produces(restful.MIME_JSON)
	ws.Route(ws.GET("/").To(h.handleNodeMetricsQuery))
	ws.Route(ws.GET("/{node}").To(h.handleNodeMetricsQuery))
	router := restful.NewContainer()
	router.Add(ws)
	query := func(path string) {
		t.Helper()
		res := httptest.NewRecorder()
		router.ServeHTTP(res, httptest.NewRequest("GET", path, nil))
		if res.Code != 200 {
			t.Fatalf("%s: %d %s", path, res.Code, res.Body)
		}
	}
	query("/nodes?view=devices")
	if len(recorder.metrics) != len(model.DeviceMetrics) {
		t.Fatalf("unexpected device metrics: %v", recorder.metrics)
	}
	query("/nodes/node1?view=devices&metrics_filter=device_gpu_utilization&start=100&end=200&step=30s")
	if recorder.node != "node1" || recorder.step != 30*time.Second || len(recorder.metrics) != 1 || recorder.metrics[0] != "device_gpu_utilization" {
		t.Fatalf("unexpected range query: %+v", recorder)
	}
	query("/nodes")
	if len(recorder.metrics) == 0 {
		t.Fatal("default node metrics are missing")
	}
	for _, name := range recorder.metrics {
		if !strings.HasPrefix(name, "node_") {
			t.Fatalf("unexpected default metric: %s", name)
		}
	}
}
