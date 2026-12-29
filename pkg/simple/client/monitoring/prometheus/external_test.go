package prometheus

import (
	"strings"
	"testing"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"
	"kubesphere.io/kubesphere/pkg/simple/client/monitoring"
)

func TestExternalQueries(t *testing.T) {
	for name := range rawMetrics {
		o := monitoring.QueryOptions{Level: monitoring.LevelCluster, ResourceFilter: ".*"}
		switch strings.Split(name, "_")[0] {
		case "workspace":
			o.Level = monitoring.LevelWorkspace
			o.WorkspaceName = "test"
		case "namespace":
			o.Level = monitoring.LevelNamespace
			o.NamespaceName = "demo"
		case "workload":
			o.Level = monitoring.LevelWorkload
			o.NamespaceName = "demo"
		case "node":
			o.Level = monitoring.LevelNode
			o.NodeName = "mgmt013"
		}
		if promQLTemplates[name] == "" {
			t.Error("unknown metric", name)
		}
		q := rawExpression(name, o)
		if _, err := parser.ParseExpr(q); err != nil {
			t.Errorf("%s: %v %s", name, err, q)
		}
		if (o.Level == monitoring.LevelNamespace || o.Level == monitoring.LevelWorkload) && !strings.Contains(q, `namespace="demo"`) {
			t.Error(name, q)
		}
	}
	o := monitoring.QueryOptions{Level: monitoring.LevelNamespace, WorkspaceName: "one", ResourceFilter: ".*"}
	if rawExpression("namespace_cpu_usage", o) != "" {
		t.Fatal("missing workspace label must not broaden query")
	}
	o = monitoring.QueryOptions{NamespaceName: "demo", WorkloadKind: "deployment", ResourceFilter: "web"}
	f := workloadFilter(o)
	if !f(model.Metric{"namespace": "demo", "workload": "Deployment:web"}) || f(model.Metric{"namespace": "demo", "workload": "Deployment:web2"}) || f(model.Metric{"namespace": "other", "workload": "Deployment:web"}) {
		t.Fatal("workload isolation")
	}
}
