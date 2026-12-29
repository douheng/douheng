package auditing

import (
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apiserver/pkg/apis/audit"
	event "kubesphere.io/kubesphere/pkg/apiserver/auditing/v1alpha1"
)

func TestNativeAuditMetadataOnly(t *testing.T) {
	a := &auditing{cache: make(chan *event.Event, 1)}
	e := &event.Event{Event: audit.Event{Verb: "create", Level: audit.LevelRequestResponse, ObjectRef: &audit.ObjectReference{APIGroup: "native.douheng.cn", Resource: "nativeclusters"}}}
	r := httptest.NewRequest("POST", "/", strings.NewReader("private-config"))
	if a.needAnalyzeRequestBody(e, r) {
		t.Fatal("native credential body exposed")
	}
	w := NewResponseCapture(httptest.NewRecorder())
	w.WriteHeader(200)
	_, _ = w.Write([]byte("private-result"))
	a.LogResponseObject(e, w)
	result := <-a.cache
	if result.ResponseStatus.Code != 200 || result.ResponseObject != nil || result.RequestObject != nil {
		t.Fatal("native audit must preserve metadata only")
	}
	e.ObjectRef.APIGroup = "example.org"
	if !a.needAnalyzeRequestBody(e, r) {
		t.Fatal("unrelated audit behavior changed")
	}
}
