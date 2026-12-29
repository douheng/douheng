/*
Copyright 2021 The KubeSphere Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/
package kubeconfig

import (
	"testing"

	certificatesv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sinformers "k8s.io/client-go/informers"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	iamv1alpha2 "kubesphere.io/api/iam/v1alpha2"

	"kubesphere.io/kubesphere/pkg/constants"
)

// DouHeng: the fake client never connects and needs no private key.
const fakeKubeConfig = `
apiVersion: v1
clusters:
- cluster:
    server: https://api.example.invalid:6443
  name: cluster.local
contexts:
- context:
    cluster: cluster.local
    user: kubernetes-admin
  name: kubernetes-admin@cluster.local
current-context: kubernetes-admin@cluster.local
kind: Config
preferences: {}
users:
- name: kubernetes-admin
  user: {}
`

func Test_operator_CreateKubeConfig(t *testing.T) {
	config, err := clientcmd.RESTConfigFromKubeConfig([]byte(fakeKubeConfig))
	if err != nil {
		t.Fatal(err)
	}
	config.CAData = []byte("test-only-ca")
	k8sClient := k8sfake.NewSimpleClientset()
	k8sInformers := k8sinformers.NewSharedInformerFactory(k8sClient, 0)
	operator := NewOperator(k8sClient, k8sInformers.Core().V1().ConfigMaps().Lister(), config)

	user1 := &iamv1alpha2.User{
		TypeMeta: metav1.TypeMeta{
			Kind:       iamv1alpha2.ResourceKindUser,
			APIVersion: iamv1alpha2.SchemeGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: "user1",
		},
	}

	if err := operator.CreateKubeConfig(user1); err != nil {
		t.Errorf("CreateKubeConfig() unexpected error %v", err)
	}

	if len(k8sClient.Actions()) != 2 {
		t.Errorf("CreateKubeConfig() unexpected action %v", k8sClient.Actions())
		return
	}

	csrCreateAction, ok := k8sClient.Actions()[0].(k8stesting.CreateActionImpl)
	if !ok {
		t.Errorf("CreateKubeConfig() unexpected action %v", k8sClient.Actions()[0])
		return
	}

	csr, ok := csrCreateAction.Object.(*certificatesv1.CertificateSigningRequest)
	if !ok {
		t.Errorf("CreateKubeConfig() unexpected object %v", csrCreateAction.Object)
		return
	}
	if csr.Labels[constants.UsernameLabelKey] != user1.Name || csr.Annotations[privateKeyAnnotation] == "" {
		t.Errorf("CreateKubeConfig() unexpected CertificateSigningRequest %v", csr)
		return
	}
	cmCreateAction := k8sClient.Actions()[1].(k8stesting.CreateActionImpl)
	if !ok {
		t.Errorf("CreateKubeConfig() unexpected action %v", k8sClient.Actions()[1])
		return
	}
	cm, ok := cmCreateAction.Object.(*corev1.ConfigMap)
	if !ok {
		t.Errorf("CreateKubeConfig() unexpected object %v", cmCreateAction.Object)
		return
	}
	if cm.Labels[constants.UsernameLabelKey] != user1.Name || len(cm.Data) == 0 {
		t.Errorf("CreateKubeConfig() unexpected ConfigMap %v", cm)
		return
	}
}
