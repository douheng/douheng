package prometheus

import (
	"context"
	"github.com/prometheus/common/model"
	"strings"
	"time"
)

// Only fixed, aggregated signals are exposed. Missing series stay unknown.
func (p prometheus) OperationsSignals(ctx context.Context, certOnly bool) (model.Vector, error) {
	v, _, e := p.client.Query(ctx, operationsQuery(certOnly), time.Now())
	if e != nil {
		return nil, e
	}
	rows, _ := v.(model.Vector)
	return rows, nil
}
func operationsQuery(certOnly bool) string {
	terms := []string{}
	for _, s := range [][2]string{
		{"leader", "min(etcd_server_has_leader)"},
		{"etcdSize", "max(etcd_mvcc_db_total_size_in_bytes) / 1073741824"},
		{"etcdDisk", "histogram_quantile(0.99,sum by(le)(rate(etcd_disk_wal_fsync_duration_seconds_bucket[5m]))) * 1000"},
		{"api", "100 * sum(rate(apiserver_request_total{code=~\"5..\"}[5m])) / sum(rate(apiserver_request_total[5m]))"},
		{"latency", "histogram_quantile(0.99,sum by(le)(rate(apiserver_request_duration_seconds_bucket{verb!~\"WATCH|CONNECT\"}[5m]))) * 1000"},
		{"dns", "sum(rate(coredns_dns_responses_total{rcode=\"SERVFAIL\"}[5m]))"},
		{"queue", "sum(scheduler_pending_pods{queue=\"unschedulable\"})"},
		{"controller", "max(leader_election_master_status{name=\"kube-controller-manager\"})"},
		{"kubelet", "min(up{job=\"kubelet\"})"},
		{"serverCert", "min(kubelet_certificate_manager_server_ttl_seconds)/86400"},
		{"clientCert", "min(kubelet_certificate_manager_client_ttl_seconds)/86400"},
		{"ingressCert", "(min(nginx_ingress_controller_ssl_expire_time_seconds)-time())/86400"},
		{"managedCert", "(min(certmanager_certificate_expiration_timestamp_seconds)-time())/86400"},
		{"network", "sum(kube_node_status_condition{condition=\"NetworkUnavailable\",status=\"true\"})"},
		{"storage", "sum(kube_persistentvolumeclaim_status_phase{phase=~\"Pending|Lost\"})"},
		{"etcdMembers", "count(etcd_server_has_leader)"},
		{"etcdLeaderCount", "sum(etcd_server_is_leader)"},
	} {
		if certOnly && !strings.HasSuffix(s[0], "Cert") {
			continue
		}
		terms = append(terms, `label_replace((`+s[1]+`),"signal","`+s[0]+`","__name__",".*")`)
	}
	return strings.Join(terms, " or ")
}
