package prometheus

import (
	"github.com/prometheus/prometheus/promql/parser"
	"strings"
	"testing"
)

func TestOperationsSignals(t *testing.T) {
	for _, only := range []bool{true, false} {
		q := operationsQuery(only)
		if _, err := parser.ParseExpr(q); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(q, "clientCert") || strings.Contains(q, "etcdDisk") == only {
			t.Fatal(q)
		}
	}
}
