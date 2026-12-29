package native

import (
	authv1 "k8s.io/api/authorization/v1"
	"testing"
)

func TestEffectiveActions(t *testing.T) {
	p := map[string]bool{"delete": false, "logs": true, "terminal": true, "update": true}
	rules := []authv1.ResourceRule{{Verbs: []string{"get"}, APIGroups: []string{""}, Resources: []string{"pods", "pods/log"}, ResourceNames: []string{"demo"}}}
	if !effectiveActions(p, rules, "", "pods", "demo")["logs"] || effectiveActions(p, rules, "", "pods", "other")["logs"] {
		t.Fatal("named log access was not respected")
	}
	rules[0].Resources = []string{"*"}
	rules[0].Verbs = []string{"*"}
	a := effectiveActions(p, rules, "", "pods", "demo")
	if a["delete"] || !a["terminal"] || !a["update"] {
		t.Fatal("incorrect intersection", a)
	}
	if effectiveActions(p, nil, "", "pods", "demo")["update"] {
		t.Fatal("missing review granted write")
	}
}
