package native

import (
	"context"
	"k8s.io/client-go/kubernetes/fake"
	"testing"
)

func TestAuditWindow(t *testing.T) {
	s := server{host: fake.NewSimpleClientset()}
	for i := 0; i < 105; i++ {
		s.recordAudit("one", auditRow{Status: i})
	}
	rows, err := s.readAudit(context.Background(), "one")
	if err != nil || len(rows) != 100 || rows[0].Status != 104 || rows[99].Status != 5 {
		t.Fatalf("history %d %v", len(rows), err)
	}
	other, err := s.readAudit(context.Background(), "two")
	if err != nil || len(other) != 0 {
		t.Fatal("history leaked")
	}
}
