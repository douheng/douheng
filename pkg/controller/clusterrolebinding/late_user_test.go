package clusterrolebinding

import (
	"context"
	"testing"
	"time"

	rbac "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/tools/cache"

	iam "kubesphere.io/api/iam/v1alpha2"
	ksfake "kubesphere.io/kubesphere/pkg/client/clientset/versioned/fake"
	ksinformers "kubesphere.io/kubesphere/pkg/client/informers/externalversions"
)

func TestLateAdminUser(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := fake.NewSimpleClientset(&rbac.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "admin-binding"},
		RoleRef:    rbac.RoleRef{Name: iam.ClusterAdmin},
		Subjects:   []rbac.Subject{{Kind: "User", Name: "admin"}},
	})
	ks := ksfake.NewSimpleClientset()
	kf := informers.NewSharedInformerFactory(client, 0)
	sf := ksinformers.NewSharedInformerFactory(ks, 0)
	c := NewController(client, kf.Rbac().V1().ClusterRoleBindings(), kf.Apps().V1().Deployments(),
		kf.Core().V1().Pods(), sf.Iam().V1alpha2().Users(), "kubectl:test")
	defer c.workqueue.ShutDown()
	kf.Start(ctx.Done())
	sf.Start(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), c.clusterRoleBindingSynced, c.userSynced) {
		t.Fatal("cache sync failed")
	}
	if err := wait.PollUntilContextCancel(ctx, 10*time.Millisecond, true, func(context.Context) (bool, error) {
		return c.workqueue.Len() > 0, nil
	}); err != nil {
		t.Fatal(err)
	}
	c.processNextWorkItem()
	if _, err := ks.IamV1alpha2().Users().Create(ctx, &iam.User{ObjectMeta: metav1.ObjectMeta{Name: "admin"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := wait.PollUntilContextCancel(ctx, 10*time.Millisecond, true, func(context.Context) (bool, error) {
		return c.workqueue.Len() > 0, nil
	}); err != nil {
		t.Fatal("user creation did not requeue the existing binding")
	}
	c.processNextWorkItem()
	if _, err := client.AppsV1().Deployments("kubesphere-controls-system").Get(ctx, "kubectl-admin", metav1.GetOptions{}); err != nil {
		t.Fatal(err)
	}
}
