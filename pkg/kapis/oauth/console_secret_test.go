// Copyright 2026 PanShu contributors. SPDX-License-Identifier: Apache-2.0
package oauth

import "testing"

func TestConsoleSecret(t *testing.T) {
	const id = "kubesphere"
	t.Setenv("DOUHENG_CONSOLE_OAUTH_SECRET", "")
	if consoleSecret(id, id) != id {
		t.Fatal("legacy client changed")
	}
	t.Setenv("DOUHENG_CONSOLE_OAUTH_SECRET", "managed")
	if consoleSecret(id, id) != "managed" || consoleSecret(id, "custom") != "custom" || consoleSecret("other", "other") != "other" {
		t.Fatal("client selection failed")
	}
}
