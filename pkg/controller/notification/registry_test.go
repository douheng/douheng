package notification

import (
	"encoding/json"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusters "kubesphere.io/api/cluster/v1alpha1"
	notify "kubesphere.io/api/notification/v2beta2"
	"testing"
)

func TestMemberNotificationImages(t *testing.T) {
	image := "registry.host:5000/team/manager:v2"
	obj := &notify.NotificationManager{Spec: notify.NotificationManagerSpec{Image: &image, Sidecars: map[string]*notify.Sidecar{"tenant": {Container: &core.Container{Image: "registry.host:5000/team/side:v1"}}}}}
	targets := []clusters.Cluster{{ObjectMeta: meta.ObjectMeta{Name: "member", Annotations: map[string]string{registryKey: "registry.member:5000"}}}, {ObjectMeta: meta.ObjectMeta{Name: "host", Labels: map[string]string{"cluster-role.kubesphere.io/host": ""}, Annotations: map[string]string{registryKey: "other"}}}}
	got, err := notificationOverrides(obj, targets)
	if err != nil || len(got) != 1 || got[0].ClusterName != "member" {
		t.Fatal(err, got)
	}
	var result notify.NotificationManagerSpec
	if err = json.Unmarshal(got[0].ClusterOverrides[0].Value.Raw, &result); err != nil {
		t.Fatal(err)
	}
	if *result.Image != "registry.member:5000/team/manager:v2" || result.Sidecars["tenant"].Image != "registry.member:5000/team/side:v1" || image != "registry.host:5000/team/manager:v2" {
		t.Fatal("registry rewrite failed or mutated source")
	}
	targets[0].Annotations[registryKey] = "bad/path"
	if _, err := notificationOverrides(obj, targets); err == nil {
		t.Fatal("accepted invalid registry")
	}
}
