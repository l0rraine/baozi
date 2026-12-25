package main

import (
	"strings"
	"testing"
)

func TestLinkUpNoteAndHintSayRelayWhenSelected(t *testing.T) {
	for action, want := range map[string]string{"发送": "开始发送", "接收": "开始接收"} {
		relay := linkUpNote("relay", action)
		if !strings.Contains(relay, "经中继") || strings.Contains(relay, "直连") || !strings.Contains(relay, want) {
			t.Fatalf("中继连结的状态行不对：%q", relay)
		}
		direct := linkUpNote("direct", action)
		if !strings.Contains(direct, "直连已建立") || !strings.Contains(direct, want) {
			t.Fatalf("直连的状态行不对：%q", direct)
		}
	}

	s := &shareWindow{}
	s.net = &netShare{win: s, role: "sender", stage: p2pTransfer, channel: "p2p", via: "relay"}
	if got := s.hint(); !strings.Contains(got, "经中继") || strings.Contains(got, "直连接") {
		t.Fatalf("中继传输时的顶栏一句还在说直连：%q", got)
	}
	s.net.via = "direct"
	if got := s.hint(); !strings.Contains(got, "直连") {
		t.Fatalf("直连传输时的顶栏一句不对：%q", got)
	}
}
