// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package ai

import (
	"bytes"
	"context"
	"fmt"
	"io"
	auth "kubesphere.io/kubesphere/pkg/apiserver/authorization/authorizer"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"encoding/json"
	"github.com/emicklei/go-restful/v3"
	v1 "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"kubesphere.io/kubesphere/pkg/apiserver/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var transport = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second}}

func enabled(r *restful.Request, api client.Client, ns string) bool {
	cfg, err := loadSettings(r.Request.Context(), api)
	return err == nil && slices.Contains(cfg.Projects, ns) && len(validation.IsDNS1123Label(ns)) == 0
}
func Register(container *restful.Container, api client.Client, a auth.Authorizer) {
	ws := runtime.NewWebService(schema.GroupVersion{Group: "ai.douheng.cn", Version: "v1alpha1"})
	registerSettings(ws, api, a)
	registerPortal(ws, api, a)
	ws.Route(ws.GET("/usage").To(usage))
	ws.Route(ws.GET("/namespaces/{namespace}/metrics/{name}").To(func(r *restful.Request, w *restful.Response) { metrics(r, w, api) }))
	ws.Route(ws.POST("/namespaces/{namespace}/chat/{name}").To(func(r *restful.Request, w *restful.Response) {
		ns, name := r.PathParameter("namespace"), r.PathParameter("name")
		if strings.HasPrefix(name, "linked.") {
			ctx := r.Request.Context()
			cfg, err := loadSettings(ctx, api)
			if err != nil || !slices.Contains(cfg.Projects, ns) || (!allowed(ctx, a, "", "update", "settings") && !allowed(ctx, a, ns, "list", "inferenceservices")) {
				w.WriteErrorString(403, "无权使用项目推理服务")
				return
			}
			target, id, err := cfg.linkedTarget(ctx, api, ns, name)
			if err != nil {
				w.WriteErrorString(409, err.Error())
				return
			}
			chat(ctx, w.ResponseWriter, r.Request.Body, target, id)
			return
		}
		if !enabled(r, api, ns) || len(validation.IsDNS1123Label(name)) != 0 {
			w.WriteErrorString(400, "未启用此项目")
			return
		}
		ctx := r.Request.Context()
		service := obj(engine, ns, name)
		svc := &v1.Service{}
		if api.Get(ctx, client.ObjectKeyFromObject(service), service) != nil || !current(service) || status(service, "phase") != "Ready" || api.Get(ctx, client.ObjectKey{Namespace: ns, Name: "ai-" + name}, svc) != nil || !meta.IsControlledBy(svc, service) || svc.Spec.Type == v1.ServiceTypeExternalName || svc.Spec.Selector[label] != name {
			w.WriteErrorString(409, "服务未就绪")
			return
		}
		chat(ctx, w.ResponseWriter, r.Request.Body, "http://ai-"+name+"."+ns+".svc:8000/v1/chat/completions", name)
	}).Produces("text/event-stream", "application/json"))
	container.Add(ws)
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func chat(ctx context.Context, w http.ResponseWriter, body io.Reader, target, name string) {
	var payload struct {
		Messages    []message `json:"messages"`
		Temperature float64   `json:"temperature"`
		Max         int       `json:"max_tokens"`
		Stream      *bool     `json:"stream"`
	}
	if json.NewDecoder(io.LimitReader(body, 131072)).Decode(&payload) != nil || len(payload.Messages) == 0 || len(payload.Messages) > 40 || payload.Temperature < 0 || payload.Temperature > 2 || payload.Max < 1 || payload.Max > 4096 {
		http.Error(w, "请检查消息长度和生成参数", 400)
		return
	}
	for _, m := range payload.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			http.Error(w, "对话角色无效", 400)
			return
		}
	}
	stream := payload.Stream == nil || *payload.Stream
	args := map[string]interface{}{"model": name, "messages": payload.Messages, "temperature": payload.Temperature, "max_tokens": payload.Max, "stream": stream}
	if stream {
		args["stream_options"] = map[string]bool{"include_usage": true}
	}
	b, _ := json.Marshal(args)
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(b))
	if err != nil {
		http.Error(w, "无效服务", 400)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := transport.Do(req)
	if err != nil {
		http.Error(w, "无法连接推理服务", 502)
		return
	}
	defer resp.Body.Close()
	if !stream && resp.StatusCode == 200 && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		var result json.RawMessage
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
			http.Error(w, "推理响应无效", 502)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(result)
		return
	}
	if !stream || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		http.Error(w, "推理失败，请检查模型对话模板和上下文长度", 502)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	buf := make([]byte, 8192)
	for {
		n, e := resp.Body.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		if e != nil {
			return
		}
	}
}

type sample struct {
	Metric map[string]string `json:"metric"`
	Values [][]interface{}   `json:"values"`
	Value  []interface{}     `json:"value"`
}

func query(ctx context.Context, expression string, period string) ([]sample, error) {
	endpoint := os.Getenv("DOUHENG_AI_PROMETHEUS")
	if endpoint == "" {
		return nil, fmt.Errorf("未配置监控")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	route := "/api/v1/query"
	params := url.Values{"query": {expression}}
	if period != "" {
		hours := map[string]int64{"1h": 1, "6h": 6, "24h": 24}[period]
		if hours == 0 {
			return nil, fmt.Errorf("无效的监控周期")
		}
		route += "_range"
		end := time.Now().Unix()
		params.Set("end", fmt.Sprint(end))
		params.Set("start", fmt.Sprint(end-3600*hours))
		params.Set("step", fmt.Sprint(30*hours))
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimSuffix(endpoint, "/")+route+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := transport.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var result struct {
		Status string
		Data   struct{ Result []sample }
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&result) != nil || result.Status != "success" {
		return nil, fmt.Errorf("查询失败")
	}
	return result.Data.Result, nil
}
func number(s sample) (float64, bool) {
	if len(s.Value) != 2 {
		return 0, false
	}
	n, e := strconv.ParseFloat(fmt.Sprint(s.Value[1]), 64)
	return n, e == nil && !math.IsInf(n, 0) && !math.IsNaN(n)
}

// Keep the per-request mean separate from the distribution of token gaps.
func latencyQueries(filter string) map[string]string {
	mean := func(metric string) string {
		rate := func(suffix string) string {
			return "sum(rate(vllm:" + metric + suffix + filter + "[5m]))"
		}
		return "(1000*" + rate("_sum") + "/" + rate("_count") + ")"
	}
	p95 := func(metric string) string {
		return "1000*histogram_quantile(0.95,sum by (le) (rate(vllm:" + metric + "_bucket" + filter + "[5m])))"
	}
	return map[string]string{
		"tpot":        mean("inter_token_latency_seconds") + " or " + mean("time_per_output_token_seconds"),
		"requestTpot": mean("request_time_per_output_token_seconds"),
		"ttftP95":     p95("time_to_first_token_seconds"),
		"gapP95":      p95("inter_token_latency_seconds") + " or " + p95("time_per_output_token_seconds"),
	}
}

func metrics(r *restful.Request, w *restful.Response, api client.Client) {
	ns, name := r.PathParameter("namespace"), r.PathParameter("name")
	if !enabled(r, api, ns) || len(validation.IsDNS1123Label(name)) > 0 {
		w.WriteErrorString(400, "服务无效")
		return
	}
	filter := fmt.Sprintf("{namespace=%q,service=%q}", ns, "ai-"+name)
	rate := func(key string) string { return "sum(rate(vllm:" + key + filter + "[5m]))" }
	expressions := map[string]string{
		"running": "sum(vllm:num_requests_running" + filter + ")",
		"waiting": "sum(vllm:num_requests_waiting" + filter + ")",
		"cache":   "100*avg(vllm:kv_cache_usage_perc" + filter + ")",
		"input":   rate("prompt_tokens_total"),
		"output":  rate("generation_tokens_total"),
		"rps":     rate("request_success_total"),
		"ttft":    "1000*" + rate("time_to_first_token_seconds_sum") + "/" + rate("time_to_first_token_seconds_count"),
	}
	for key, expr := range latencyQueries(filter) {
		expressions[key] = expr
	}
	httpRate := func(status string) string {
		return "sum(rate(http_requests_total" + strings.TrimSuffix(filter, "}") + `,handler=~"/v1/.*",status=~"` + status + `"}[5m]))`
	}
	expressions["errors"] = "100*(" + httpRate("[45]..") + " or vector(0))/" + httpRate(".+")
	parts := []string{}
	for key, v := range expressions {
		parts = append(parts, fmt.Sprintf("label_replace((%s),\"indicator\",%q,\"\",\".*\")", v, key))
	}
	period := r.QueryParameter("period")
	rows, err := query(r.Request.Context(), strings.Join(parts, " or "), period)
	if err != nil {
		w.WriteErrorString(503, "监控查询失败")
		return
	}
	if period != "" {
		series := map[string][][2]interface{}{}
		for _, row := range rows {
			key := row.Metric["indicator"]
			for _, pair := range row.Values {
				if len(pair) != 2 {
					continue
				}
				var value interface{}
				if v, ok := number(sample{Value: pair}); ok {
					value = v
				}
				series[key] = append(series[key], [2]interface{}{pair[0], value})
			}
		}
		_ = w.WriteEntity(map[string]interface{}{"series": series})
		return
	}
	out := map[string]float64{}
	for _, row := range rows {
		if v, ok := number(row); ok {
			out[row.Metric["indicator"]] = v
		}
	}
	_ = w.WriteEntity(map[string]interface{}{"metrics": out})
}

func usage(r *restful.Request, w *restful.Response) {
	period := r.QueryParameter("period")
	switch period {
	case "1h", "24h", "7d", "30d":
	default:
		w.WriteErrorString(400, "时间范围无效")
		return
	}
	// One recorded sample per minute, no interpolation across missing scrapes.
	fields := []string{"namespace", "node", "resource", "pool", "creator", "device"}
	parts := []string{}
	for _, key := range []string{"cards", "observed", "busy", "idle"} {
		expr := "sum by (" + strings.Join(fields, ",") + ") (sum_over_time(douheng:gpu_" + key + "[" + period + "]))/60"
		parts = append(parts, fmt.Sprintf("label_replace((%s),\"indicator\",%q,\"\",\".*\")", expr, key))
	}
	rows, err := query(r.Request.Context(), strings.Join(parts, " or "), "")
	if err != nil {
		w.WriteErrorString(503, "计量查询失败，请检查 Prometheus 和记录规则")
		return
	}
	out := map[string]map[string]interface{}{}
	for _, row := range rows {
		v, ok := number(row)
		if !ok {
			continue
		}
		labels := map[string]interface{}{}
		for _, k := range fields {
			labels[k] = row.Metric[k]
		}
		key, _ := json.Marshal(labels)
		if out[string(key)] == nil {
			out[string(key)] = labels
		}
		out[string(key)][row.Metric["indicator"]] = v
	}
	result := map[string]interface{}{"items": out}
	if len(out) == 0 {
		result["accounting"] = accountingStatus(r.Request.Context())
	}
	_ = w.WriteEntity(result)
}
