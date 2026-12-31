package ai

import (
	"strings"
	"testing"
)

func TestLatencyQueries(t *testing.T) {
	const scope = `{namespace="p",service="ai-model"}`
	q := latencyQueries(scope)
	for key, query := range q {
		if strings.Count(query, scope) == 0 || strings.Count(query, scope) != strings.Count(query, "vllm:") {
			t.Fatalf("%s lost service scope: %s", key, query)
		}
	}
	if !strings.Contains(q["tpot"], "inter_token_latency_seconds_sum") || !strings.Contains(q["tpot"], " or ") || !strings.Contains(q["tpot"], "vllm:time_per_output_token_seconds_count") || strings.Contains(q["tpot"], "request_time") {
		t.Fatal(q)
	}
	if !strings.Contains(q["requestTpot"], "request_time_per_output_token_seconds_sum") || !strings.Contains(q["ttftP95"], "sum by (le)") || !strings.Contains(q["gapP95"], "histogram_quantile(0.95") {
		t.Fatal(q)
	}
}
