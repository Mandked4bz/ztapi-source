package bridgeapi

import (
	"strings"
	"testing"
)

func TestS90R1AllowAndAck(t *testing.T) {
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	for _, v := range []string{"", "0", "*,107", "107,", "107,bad", "-107", "  "} {
		t.Setenv("TELEGRAM_AI_ALLOW_UIDS", v)
		if AIAllowed(107) {
			t.Fatal("invalid allowlist permitted")
		}
	}
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107, 108")
	if !AIAllowed(107) || !AIAllowed(108) || AIAllowed(109) {
		t.Fatal("wrong allowed set")
	}
	a := AIInput{Op: "ack", Generation: strings.Repeat("a", 64), Task: strings.Repeat("b", 64)}
	if !a.Valid() {
		t.Fatal("ACK refused")
	}
	a.Text = "payload"
	if a.Valid() {
		t.Fatal("nonempty ACK allowed")
	}
}
