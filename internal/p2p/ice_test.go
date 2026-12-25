package p2p

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestFetchICEUsesRoomScopedEndpointAndCleansServers(t *testing.T) {
	var gotPath, gotQuery, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotMethod = r.URL.Path, r.URL.RawQuery, r.Method
		_, _ = w.Write([]byte(`{
			"relay": true,
			"iceServers": [
				{"urls": ["stun:stun.cloudflare.com:3478", "http://not-an-ice-server"]},
				{"urls": ["turn:turn.cloudflare.com:3478?transport=udp"], "username": "u1", "credential": "p1", "extra": "drop"},
				{"urls": ["turn:turn.cloudflare.com:443?transport=tcp"], "username": "u2"},
				{"urls": ["not-a-url"]}
			]
		}`))
	}))
	defer srv.Close()

	cfg, err := FetchICE(context.Background(), srv.URL+"/", "abc234", "receiver")
	if err != nil {
		t.Fatalf("FetchICE 失败：%v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/ice" || gotQuery != "code=abc234&role=receiver" {
		t.Fatalf("申请 URL 不对：%s %s?%s", gotMethod, gotPath, gotQuery)
	}
	if !cfg.Relay {
		t.Fatal("有带凭证的 TURN 组，Relay 应为 true")
	}
	if len(cfg.Servers) != 2 {
		t.Fatalf("应留下 1 组 STUN + 1 组合法 TURN，实际：%+v", cfg.Servers)
	}
	if len(cfg.Servers[0].URLs) != 1 || cfg.Servers[0].URLs[0] != "stun:stun.cloudflare.com:3478" {
		t.Fatalf("STUN 里的坏 URL 没剔掉：%+v", cfg.Servers[0])
	}
	turn := cfg.Servers[1]
	if turn.Username != "u1" || turn.Credential != "p1" || len(turn.URLs) != 1 {
		t.Fatalf("TURN 组不对：%+v", turn)
	}
}

func TestFetchICEDoesNotTrustRelayFlagAndRejectsBadReplies(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"only stun despite flag", 200, `{"relay":true,"iceServers":[{"urls":["stun:stun.cloudflare.com:3478"]}]}`},
		{"empty list", 200, `{"iceServers":[]}`},
		{"bad json", 200, `{`},
		{"upstream error", 502, `{"error":"turn_credentials_unavailable"}`},
		{"missing credentials", 200, `{"iceServers":[{"urls":["turn:turn.cloudflare.com:3478"],"username":"u"}]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			cfg, err := FetchICE(context.Background(), srv.URL, "abc234", "sender")
			if c.name == "only stun despite flag" {
				if err != nil || cfg.Relay || len(cfg.Servers) != 1 {
					t.Fatalf("只有 STUN 时应保留直连配置且 Relay=false：cfg=%+v err=%v", cfg, err)
				}
				return
			}
			if err == nil || len(cfg.Servers) != 0 {
				t.Fatalf("应拒绝这份配置：cfg=%+v err=%v", cfg, err)
			}
		})
	}
}

func TestFetchICEValidatesAddressAndIdentity(t *testing.T) {
	if _, err := iceURL("", "abc234", "sender"); err == nil {
		t.Fatal("空地址应报错")
	}
	if _, err := iceURL("https://x.dev", "abc23", "sender"); err == nil {
		t.Fatal("5 位短码应报错")
	}
	if _, err := iceURL("https://x.dev", "abc234", "spy"); err == nil {
		t.Fatal("非法角色应报错")
	}
	got, err := iceURL("wss://signal.example/", "abc234", "sender")
	if err != nil || got != "https://signal.example/ice?code=abc234&role=sender" {
		t.Fatalf("ws 地址没归成 https：%q %v", got, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := FetchICE(ctx, "http://127.0.0.1:1", "abc234", "sender"); err == nil {
		t.Fatal("连不上服务应报错")
	}
}

func TestNewAppliesFetchedICEServersWithPasswordCredentials(t *testing.T) {
	servers, relay := cleanICEServers([]ICEServer{
		{URLs: []string{"stun:stun.cloudflare.com:3478"}},
		{URLs: []string{"turn:turn.cloudflare.com:3478?transport=udp"}, Username: "u", Credential: "p"},
	})
	if !relay {
		t.Fatal("应识别出 TURN")
	}
	peer, err := New(Options{ICEServers: servers})
	if err != nil {
		t.Fatalf("带 TURN 配置建 PeerConnection 失败：%v", err)
	}
	defer peer.Close()
	got := peer.pc.GetConfiguration().ICEServers
	if len(got) != 2 {
		t.Fatalf("ICE 服务器组数不对：%+v", got)
	}
	turn := got[1]
	if turn.Username != "u" || turn.Credential != "p" || turn.CredentialType != webrtc.ICECredentialTypePassword {
		t.Fatalf("TURN 凭证没交给 WebRTC（CredentialType 必须是 password）：%+v", turn)
	}

	// 只留一份坏的 TURN 组不应让整个连接创建失败；测试里干脆给合法 STUN 即可。
	fallback, err := New(Options{})
	if err != nil {
		t.Fatalf("回退直连失败：%v", err)
	}
	defer fallback.Close()
	if len(fallback.pc.GetConfiguration().ICEServers) == 0 {
		t.Fatal("未取到中继配置时应保留默认 STUN")
	}
}

func TestCleanICEServersDoesNotCountUnusableTurn(t *testing.T) {
	servers, relay := cleanICEServers([]ICEServer{{
		URLs:       []string{"stun:stun.cloudflare.com:3478", "turn:turn.cloudflare.com:notaport?transport=udp"},
		Username:   "u",
		Credential: "p",
	}})
	if relay {
		t.Fatalf("TURN URL 解析失败时不能报 relay=true：%+v", servers)
	}
	if len(servers) != 1 || len(servers[0].URLs) != 1 || servers[0].URLs[0] != "stun:stun.cloudflare.com:3478" {
		t.Fatalf("应只保留可解析的 STUN URL：%+v", servers)
	}
	if servers[0].Username != "" || servers[0].Credential != "" {
		t.Fatalf("仅 STUN 的组不该继续带凭证：%+v", servers[0])
	}
}

func TestConnectionFailureExplainsRelayState(t *testing.T) {
	noRelay := connectionFailed(false).Error()
	if !strings.Contains(noRelay, "没有可用的中继") || strings.Contains(noRelay, "中继兜底") {
		t.Fatalf("没配中继的失败文案不对：%s", noRelay)
	}
	withRelay := connectionFailed(true).Error()
	if !strings.Contains(withRelay, "直连和中继都没走通") {
		t.Fatalf("配了中继仍失败的文案不对：%s", withRelay)
	}
}

// 防止误把候选类型 JSON 里的 relay 标志当成已选中；选中对的判定在 test 里
// 由 loopback 连接覆盖（没有中继候选，必须报 direct）。
func TestLoopbackCandidateTypeIsDirect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	offerer, answerer := newLoopbackPair(t, ctx)
	defer offerer.Close()
	defer answerer.Close()
	for name, peer := range map[string]*Peer{"offerer": offerer, "answerer": answerer} {
		if got := peer.CandidateType(); got != "direct" {
			t.Fatalf("%s 只走 host 候选，应报 direct，实际 %q", name, got)
		}
	}
}
