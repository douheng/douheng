package native

import "testing"

func TestNativeRelayLifecycle(t *testing.T) {
	c := cluster{UID: "test", Name: "member"}
	h := timeline{Events: []alarm{{Kind: "cpu", Start: 100}}}
	if p, _ := pending(c, h, 120); len(p) != 0 {
		t.Fatal("default delivery")
	}
	h.Relay.Enabled = true
	p, _ := pending(c, h, 120)
	if len(p) != 1 || p[0].Labels["member_uid"] != "test" || p[0].End.Unix() != 420 {
		t.Fatal(p)
	}
	h.Events[0].Sent = true
	h.Events[0].End = 150
	p, _ = pending(c, h, 200)
	if len(p) != 1 || p[0].End.Unix() != 150 {
		t.Fatal(p)
	}
	h.Events[0].Resolved = true
	if p, _ := pending(c, h, 240); len(p) != 0 {
		t.Fatal("duplicate resolve")
	}
}
