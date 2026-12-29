package prometheus

import (
	"regexp"
	"strings"

	"github.com/prometheus/common/model"
	"kubesphere.io/kubesphere/pkg/simple/client/monitoring"
)

// Keep the installation's recording rules on the fast path. Only retry an
// empty result, never a real zero, timeout, permission error or partial series.
func rawExpression(metric string, o monitoring.QueryOptions) string {
	expr := rawMetrics[metric]
	switch o.Level {
	case monitoring.LevelNode:
		return makeNodeMetricExpr(expr, o)
	case monitoring.LevelWorkspace:
		return makeWorkspaceMetricExpr(expr, o)
	case monitoring.LevelNamespace:
		// A namespace name alone cannot establish workspace membership.
		if o.WorkspaceName != "" {
			return ""
		}
		if expr == "" && strings.HasPrefix(metric, "namespace_") && strings.Contains(promQLTemplates[metric], "kube_namespace_labels{$1}") {
			expr = strings.ReplaceAll(promQLTemplates[metric], "kube_namespace_labels{$1}", `group by(namespace) (kube_namespace_status_phase{phase="Active",$1} == 1)`)
		}
		return makeNamespaceMetricExpr(expr, o)
	case monitoring.LevelWorkload:
		if o.NamespaceName == "" {
			return ""
		}
		return makeWorkloadMetricExpr(metric, strings.ReplaceAll(expr, "$ns", `namespace="`+o.NamespaceName+`"`), o)
	case monitoring.LevelCluster, monitoring.LevelComponent:
		return expr
	}
	return ""
}

var rawMetrics = externalMetrics()

func externalMetrics() map[string]string {
	const (
		cores    = `group by(instance,cpu)(node_cpu_seconds_total{mode="idle"})`
		cpu      = `max by(instance,cpu) (rate(node_cpu_seconds_total{mode="idle"}[5m]))`
		total    = `max by(instance) (node_memory_MemTotal_bytes)`
		free     = `max by(instance) (node_memory_MemAvailable_bytes)`
		running  = `sum(max by(namespace,pod,uid)(kube_pod_status_phase{phase="Running"}))`
		offline  = `max by(node)(kube_node_status_condition{condition="Ready",status!="true"})`
		files    = `{device=~"/dev/.*",device!~"/dev/loop[0-9]+",node!="",$1}`
		podInfo  = `group by(node,namespace,pod,uid)(kube_pod_info{node!="",$1})`
		schedule = `scheduler_schedule_attempts_total`
	)
	m := map[string]string{
		"cluster_cpu_total":                   "count(" + cores + ")",
		"cluster_cpu_usage":                   completeUsage(cpu, cores, "round(sum(clamp(1 - "+cpu+",0,1)),0.001)"),
		"cluster_memory_total":                "sum(" + total + ")",
		"cluster_memory_available":            "sum(" + free + ")",
		"cluster_memory_usage_wo_cache":       completeUsage(free, total, "sum("+total+" - "+free+")"),
		"cluster_pod_running_count":           running,
		"cluster_pod_count":                   `sum(max by(namespace,pod,uid)(kube_pod_status_scheduled{condition="true"}))`,
		"cluster_pod_utilisation":             running + ` / (sum(max by(node)(kube_node_status_capacity{resource="pods"})) > 0)`,
		"cluster_node_offline":                "sum(" + offline + ")",
		"cluster_node_offline_ratio":          "avg(" + offline + ")",
		"node_pod_count":                      "count by(node)(" + podInfo + ")",
		"node_pod_succeeded_count":            podPhase("Succeeded"),
		"node_pod_utilisation":                podPhase("Running") + ` / (max by(node)(kube_node_status_capacity{resource="pods",$1}) > 0)`,
		"apiserver_up_sum":                    `sum(up{job="apiserver"})`,
		"scheduler_up_sum":                    `sum(up{job="kube-scheduler"})`,
		"scheduler_schedule_attempts":         "sum by(result)(" + schedule + ")",
		"scheduler_schedule_attempt_rate":     "sum by(result)(rate(" + schedule + "[5m]))",
		"scheduler_e2e_scheduling_latency":    meanDuration("scheduler_scheduling_attempt_duration_seconds", "", ""),
		"etcd_server_up_total":                `sum(up{job=~"etcd|kube-etcd"})`,
		"etcd_mvcc_db_size":                   "avg(etcd_mvcc_db_total_size_in_bytes)",
		"etcd_server_proposals_pending_count": "avg(etcd_server_proposals_pending)",
	}
	for _, interval := range []string{"1", "5", "15"} {
		name := "load" + interval
		m["node_"+name] = `max by(node)(node_` + name + `{node!="",$1}) / count by(node)(group by(node,cpu)(node_cpu_seconds_total{mode="idle",node!="",$1}))`
		if interval == "1" {
			// The node ranking also reads the host address from the load series.
			load := m["node_"+name]
			m["node_"+name] = "(" + load + `) * on(node) group_left(host_ip) label_replace(topk by(node)(1,group by(node,internal_ip)(kube_node_info{internal_ip!="",$1})),"host_ip","${1}","internal_ip","(.+)") or on(node) (` + load + ")"
		}
		m["cluster_"+name] = "sum(max by(instance)(node_" + name + ")) / count(" + cpu + ")"
	}
	for key, metric := range map[string]string{"read_iops": "reads_completed", "write_iops": "writes_completed", "read_throughput": "read_bytes", "write_throughput": "written_bytes"} {
		counter := "node_disk_" + metric + "_total"
		m["cluster_disk_"+key] = `sum(max by(instance,device)(rate(` + counter + `{device!~"loop.*|ram.*"}[5m])))`
		m["node_disk_"+key] = `sum by(node)(max by(node,device)(rate(` + counter + `{device!~"loop.*|ram.*",node!="",$1}[5m])))`
	}
	for key, direction := range map[string]string{"received": "receive", "transmitted": "transmit"} {
		counter := "node_network_" + direction + "_bytes_total"
		m["cluster_net_bytes_"+key] = `sum(max by(instance,device)(rate(` + counter + `{device!~"veth.*|lo"}[5m])))`
		m["node_net_bytes_"+key] = `sum by(node)(max by(node,device)(rate(` + counter + `{device!~"veth.*|lo",node!="",$1}[5m])))`
	}
	for _, prefix := range []string{"node_", "cluster_"} {
		m[prefix+"net_utilisation"] = m[prefix+"net_bytes_received"] + " + " + m[prefix+"net_bytes_transmitted"]
	}
	for _, by := range []string{"", " by(verb)"} {
		prefix := "apiserver_request_"
		if by != "" {
			prefix += "by_verb_"
		}
		m[prefix+"rate"] = "sum" + by + "(rate(apiserver_request_total[5m]))"
		m[prefix+"latencies"] = meanDuration("apiserver_request_duration_seconds", by, `{subresource!="log",verb!~"LIST|WATCH|WATCHLIST|PROXY|CONNECT"}`)
	}
	fs := func(name string) string { return "max by(node,device)(node_filesystem_" + name + files + ")" }
	size, avail := fs("size_bytes"), fs("avail_bytes")
	m["node_device_size_usage"] = size + " - " + avail
	m["node_device_size_utilisation"] = "1 - " + avail + " / (" + size + " > 0)"
	m["node_disk_size_capacity"] = "sum by(node)(" + size + ")"
	m["node_disk_size_available"] = "sum by(node)(" + avail + ")"
	m["node_disk_size_usage"] = "sum by(node)(" + size + " - " + avail + ")"
	m["node_disk_size_utilisation"] = m["node_disk_size_usage"] + " / (" + m["node_disk_size_capacity"] + " > 0)"
	for _, prefix := range []string{"node_", "cluster_"} {
		sum := "sum by(node)"
		if prefix == "cluster_" {
			sum = "sum"
		}
		for suffix, expr := range map[string]string{"total": fs("files"), "usage": fs("files") + " - " + fs("files_free")} {
			if prefix == "cluster_" {
				expr = strings.ReplaceAll(expr, `,node!="",$1`, "")
				expr = strings.ReplaceAll(expr, "by(node,device)", "by(instance,device)")
			}
			m[prefix+"disk_inode_"+suffix] = sum + "(" + expr + ")"
		}
		m[prefix+"disk_inode_utilisation"] = m[prefix+"disk_inode_usage"] + " / (" + m[prefix+"disk_inode_total"] + " > 0)"
	}
	for _, state := range []string{"applied", "committed", "failed"} {
		m["etcd_server_proposals_"+state+"_rate"] = "avg(rate(etcd_server_proposals_" + state + "_total[5m]))"
	}
	for _, kind := range []string{"wal_fsync", "backend_commit"} {
		m["etcd_disk_"+kind+"_duration"] = meanDuration("etcd_disk_"+kind+"_duration_seconds", "", "")
	}
	addPodHealth(m)
	addApplicationMetrics(m)
	return m
}

func meanDuration(metric, by, filter string) string {
	sum := func(s string) string { return "sum" + by + "(rate(" + metric + s + filter + "[5m]))" }
	return sum("_sum") + " / (" + sum("_count") + " > 0)"
}

func podPhase(phase string) string {
	return `sum by(node)(group by(node,namespace,pod,uid)(kube_pod_info{node!="",$1}) * on(namespace,pod,uid) group_left max by(namespace,pod,uid)(kube_pod_status_phase{phase="` + phase + `"}))`
}

func addApplicationMetrics(m map[string]string) {
	// Build the workload label before applying the requested name and kind.
	// Keep the namespace constraint on every raw selector.
	const owner = `max by(namespace,pod,owner_kind,owner_name)(kube_pod_owner{$ns,owner_is_controller="true"})`
	const deployment = `label_replace(label_replace(max by(namespace,replicaset,owner_name)(kube_replicaset_owner{$ns,owner_kind="Deployment"}),"deployment","${1}","owner_name","(.+)"),"owner_name","${1}","replicaset","(.+)")`
	const mapped = `label_replace(label_replace((max by(namespace,pod,owner_kind,owner_name)(kube_pod_owner{$ns,owner_kind="ReplicaSet",owner_is_controller="true"}) * on(namespace,owner_name) group_left(deployment) ` + deployment + `),"owner_kind","Deployment","owner_kind","ReplicaSet"),"owner_name","${1}","deployment","(.+)")`
	const owners = `label_join((` + mapped + ` or on(namespace,pod) ` + owner + `),"workload",":","owner_kind","owner_name")`
	for name, metric := range map[string]string{"cpu_usage": "container_cpu_usage_seconds_total", "memory_usage": "container_memory_usage_bytes", "memory_usage_wo_cache": "container_memory_working_set_bytes", "net_bytes_received": "container_network_receive_bytes_total", "net_bytes_transmitted": "container_network_transmit_bytes_total"} {
		labels := `container!="",container!="POD",pod!=""`
		group := "namespace,pod,container"
		if strings.HasPrefix(name, "net_") {
			labels = `pod!="",interface!~"lo.*|veth.*|cali.*|cni.*|flannel.*|docker.*"`
			group = "namespace,pod,interface"
		}
		raw := metric + "{" + labels + ",$ns}"
		if strings.HasSuffix(metric, "_total") {
			raw = "rate(" + raw + "[5m])"
		}
		raw = "max by(" + group + ")(" + raw + ")"
		m["namespace_"+name] = "sum by(namespace)(" + strings.ReplaceAll(raw, "$ns", `namespace!="",$1`) + ")"
		if !strings.HasPrefix(name, "net_") {
			m["workspace_"+name] = "sum by(workspace)(sum by(namespace)(" + strings.ReplaceAll(raw, "$ns", `namespace!=""`) + `) * on(namespace) group_left(workspace) group by(namespace,workspace)(kube_namespace_labels{workspace!="",$1}))`
		}
		m["workload_"+name] = "sum by(namespace,workload,owner_kind)(sum by(namespace,pod)(" + raw + ") * on(namespace,pod) group_left(workload,owner_kind) (" + owners + "))"
	}
	for kind, metrics := range map[string][]string{
		"deployment":  {"Deployment", "kube_deployment_spec_replicas", "kube_deployment_status_replicas_available"},
		"daemonset":   {"DaemonSet", "kube_daemonset_status_desired_number_scheduled", "kube_daemonset_status_number_available"},
		"statefulset": {"StatefulSet", "kube_statefulset_replicas", "kube_statefulset_status_replicas_ready"},
	} {
		by := "max by(namespace," + kind + ")"
		ratio := "clamp_min(1 - " + by + "(" + metrics[2] + "{$2}) / (" + by + "(" + metrics[1] + "{$2}) > 0),0)"
		m["workload_"+kind+"_unavailable_replicas_ratio"] = `label_join(label_replace(` + ratio + `,"owner_kind","` + metrics[0] + `","",""),"workload",":","owner_kind","` + kind + `")`
	}
}

// Raw workload series acquire their final label after the owner join.
func workloadFilter(o monitoring.QueryOptions) func(model.Metric) bool {
	kind := map[string]string{"deployment": Deployment, "daemonset": DaemonSet, "statefulset": StatefulSet}[o.WorkloadKind]
	if kind == "" {
		kind = ".*"
	}
	re, err := regexp.Compile("^" + kind + ":(" + o.ResourceFilter + ")$")
	return func(m model.Metric) bool {
		return err == nil && string(m["namespace"]) == o.NamespaceName && re.MatchString(string(m["workload"]))
	}
}

// Count non-completed pods that are not Ready, excluding normal container creation.
// Use a zero baseline only for groups with observed status samples.
func addPodHealth(m map[string]string) {
	for _, scope := range []string{"cluster", "node", "namespace"} {
		group, filter := "", ""
		if scope == "node" {
			group = " by(node)"
		}
		if scope == "namespace" {
			group = " by(namespace)"
			filter = ",$1"
		}
		active := `max by(namespace,pod,uid)(kube_pod_status_phase{phase!="Succeeded"` + filter + `} == 1)`
		if scope == "node" {
			active = `group by(node,namespace,pod,uid)(kube_pod_info{node!="",$1}) and on(namespace,pod,uid) ` + active
		}
		active += ` and on(namespace,pod,uid) (kube_pod_status_ready{condition="true"` + filter + `} or (kube_pod_status_phase{phase!~"Running|Succeeded"` + filter + `} == 1))`
		ready := `(kube_pod_status_ready{condition="true"` + filter + `} == 1)`
		creating := `(kube_pod_container_status_waiting_reason{reason="ContainerCreating"` + filter + `} > 0)`
		total := "count" + group + "(" + active + ")"
		count := "(count" + group + "(" + active + " unless on(namespace,pod,uid) " + ready + " unless on(namespace,pod,uid) " + creating + ") or " + total + " * 0)"
		m[scope+"_pod_abnormal_count"] = count
		m[scope+"_pod_abnormal_ratio"] = count + " / (" + total + " > 0)"
	}
}

// Do not present an incomplete scrape as idle capacity. A missing numerator
// leaves a gap in the trend instead of overstating remaining resources.
func completeUsage(samples, capacity, used string) string {
	return used + " unless on() (" + capacity + " unless " + samples + ")"
}
