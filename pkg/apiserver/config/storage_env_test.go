// Copyright 2026 PanShu contributors. SPDX-License-Identifier: Apache-2.0
package config

import (
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestInternalStorageEnvironment(t *testing.T) {
	v := viper.New()
	v.SetConfigType("yaml")
	v.SetEnvPrefix("kubesphere")
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	for _, prefix := range []string{"KUBESPHERE_S3_", "KUBESPHERE_OPENPITRIX_S3_"} {
		t.Setenv(prefix+"ACCESSKEYID", "test-id")
		t.Setenv(prefix+"SECRETACCESSKEY", "test-value")
	}
	const pair = "{accessKeyID: '', secretAccessKey: '', endpoint: 'http://minio'}"
	if err := v.ReadConfig(strings.NewReader("s3: " + pair + "\nopenpitrix:\n  s3: " + pair)); err != nil {
		t.Fatal(err)
	}
	cfg := New()
	if err := v.Unmarshal(cfg); err != nil {
		t.Fatal(err)
	}
	a, b := cfg.S3Options, cfg.OpenPitrixOptions.S3Options
	if a.AccessKeyID != "test-id" || a.SecretAccessKey != "test-value" ||
		b.AccessKeyID != a.AccessKeyID || b.SecretAccessKey != a.SecretAccessKey {
		t.Fatal("internal storage must load both Secret references")
	}
}
