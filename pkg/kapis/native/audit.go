// Copyright (c) 2026 PanShu author (gjing1st)
// SPDX-License-Identifier: LicenseRef-PanShu-Community-1.0
// Internal use permitted. Commercial redistribution requires permission. See LICENSING.md.

package native

import (
	"context"
	"encoding/json"
	"fmt"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"k8s.io/klog/v2"
	"time"
)

type auditRow struct {
	Time                                   time.Time
	Actor, Verb, Resource, Namespace, Name string
	Status                                 int
}

func (s *server) loadAudit(ctx context.Context, id string) (*core.ConfigMap, []auditRow, error) {
	name := "dh-native-audit-" + id
	cm, err := s.host.CoreV1().ConfigMaps(space).Get(ctx, name, meta.GetOptions{})
	rows := []auditRow{}
	if apierrors.IsNotFound(err) {
		return &core.ConfigMap{ObjectMeta: meta.ObjectMeta{Name: name, Namespace: space, Labels: map[string]string{Group + "/audit": id}}, Data: map[string]string{}}, rows, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if cm.Labels[Group+"/audit"] != id {
		return nil, nil, fmt.Errorf("unexpected audit object")
	}
	err = json.Unmarshal([]byte(cm.Data["records"]), &rows)
	return cm, rows, err
}
func (s *server) readAudit(ctx context.Context, id string) ([]auditRow, error) {
	_, rows, err := s.loadAudit(ctx, id)
	return rows, err
}
func (s *server) recordAudit(id string, entry auditRow) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	store := s.host.CoreV1().ConfigMaps(space)
	err := retry.OnError(retry.DefaultRetry, func(e error) bool { return apierrors.IsConflict(e) || apierrors.IsAlreadyExists(e) }, func() error {
		cm, rows, e := s.loadAudit(ctx, id)
		if e != nil {
			return e
		}
		if len(rows) > 99 {
			rows = rows[:99]
		}
		data, e := json.Marshal(append([]auditRow{entry}, rows...))
		if e != nil {
			return e
		}
		cm.Data["records"] = string(data)
		if len(rows) == 0 && cm.ResourceVersion == "" && cm.UID == "" {
			_, e = store.Create(ctx, cm, meta.CreateOptions{})
		} else {
			_, e = store.Update(ctx, cm, meta.UpdateOptions{})
		}
		return e
	})
	if err != nil {
		klog.Warningf("native audit history unavailable for %s: %v", id, err)
	}
}
