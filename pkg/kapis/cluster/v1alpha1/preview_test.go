package v1alpha1

import (
	"context"
	"encoding/json"
	"kubesphere.io/api/cluster/v1alpha1"
	"strings"
	"testing"
)

func TestPreviewRejectsExternalCredentials(t *testing.T) {
	for _, auth := range []string{"tokenFile: /tmp/example", "exec: {command: example}", "client-key: /tmp/example"} {
		raw := "apiVersion: v1\nkind: Config\ncurrent-context: test\ncontexts:\n- name: test\n  context: {cluster: c, user: u}\nclusters:\n- name: c\n  cluster: {server: 'https://example.invalid'}\nusers:\n- name: u\n  user:\n    token: never-echo-this\n    " + auth + "\n"
		c := &v1alpha1.Cluster{}
		c.Spec.Connection.KubeConfig = []byte(raw)
		result := (&handler{}).previewCluster(context.Background(), c)
		body, _ := json.Marshal(result)
		if strings.Contains(string(body), "never-echo-this") || !strings.Contains(string(body), "本地文件") {
			t.Fatal("expected a sanitized local configuration error")
		}
	}
}
