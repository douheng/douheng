// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"strings"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// One rules review per namespace, not one request per row. Do not return the
// rules themselves: they may refer to unrelated resources or object names.
func narrowGrants(ctx context.Context, k kubernetes.Interface, res, ns string, grants map[string]bool, rows []map[string]interface{}) bool {
	complete := true
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	group := editable[res].group
	if ns == "" {
		// A namespace rules review could include RoleBindings that don't grant cluster access.
		for verb, ok := range grants {
			if !ok {
				continue
			}
			a := &authv1.ResourceAttributes{Resource: res, Group: group, Version: "v1", Verb: verb}
			result, err := k.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{ResourceAttributes: a}}, meta.CreateOptions{})
			if err != nil || result.Status.EvaluationError != "" {
				complete = false
			}
			grants[verb] = err == nil && result.Status.Allowed && !result.Status.Denied && result.Status.EvaluationError == ""
		}
		return complete
	}
	review, err := k.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authv1.SelfSubjectRulesReview{Spec: authv1.SelfSubjectRulesReviewSpec{Namespace: ns}}, meta.CreateOptions{})
	var rules []authv1.ResourceRule
	if err == nil {
		rules = review.Status.ResourceRules
	}
	for _, row := range rows {
		name, _ := row["name"].(string)
		row["grants"] = effectiveActions(grants, rules, group, res, name)
	}
	for verb, ok := range effectiveActions(grants, rules, group, res, "") {
		grants[verb] = ok
	}
	return err == nil && !review.Status.Incomplete && review.Status.EvaluationError == ""
}

func effectiveActions(platform map[string]bool, rules []authv1.ResourceRule, group, res, name string) map[string]bool {
	contains := func(values []string, target string) bool {
		for _, v := range values {
			if v == target {
				return true
			}
		}
		return false
	}
	matches := func(values []string, target string) bool { return contains(values, "*") || contains(values, target) }
	allowed := func(verb, resource string) bool {
		for _, r := range rules {
			if !matches(r.Verbs, verb) || !matches(r.APIGroups, group) {
				continue
			}
			if !matches(r.Resources, resource) {
				parts := strings.SplitN(resource, "/", 2)
				if len(parts) != 2 || !contains(r.Resources, "*/"+parts[1]) {
					continue
				}
			}
			if len(r.ResourceNames) == 0 || name != "" && contains(r.ResourceNames, name) {
				return true
			}
		}
		return false
	}
	out := map[string]bool{}
	for key, ok := range platform {
		if !ok {
			continue
		}
		switch key {
		case "logs":
			out[key] = allowed("get", "pods/log") && allowed("get", "pods")
		case "terminal":
			out[key] = allowed("create", "pods/exec") && allowed("get", "pods")
		case "history":
			out[key] = allowed("list", revisionResource(res)) && allowed("get", res) && allowed("update", res)
		case "scale":
			out[key] = allowed("get", res+"/scale") && allowed("update", res+"/scale")
		default:
			out[key] = allowed(key, res)
		}
	}
	return out
}
