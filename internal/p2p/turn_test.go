package p2p

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/pion/turn/v5"
)

// startLocalTURN 起一个只认这一组凭证的本地 TURN 服务器，供测试在没有外网、
// 没有 Cloudflare key 的情况下真的走一遍中继分配和候选对选择。
func startLocalTURN(t *testing.T) ([]ICEServer, func()) {
	t.Helper()
	const (
		realm = "baozi.test"
		user  = "local-user"
		pass  = "local-pass"
	)
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("TURN 监听失败：%v", err)
	}
	key := turn.GenerateAuthKey(user, realm, pass)
	server, err := turn.NewServer(turn.ServerConfig{
		Realm: realm,
		AuthHandler: func(ra *turn.RequestAttributes) (string, []byte, bool) {
			if ra.Username == user {
				return user, key, true
			}
			return "", nil, false
		},
		PacketConnConfigs: []turn.PacketConnConfig{{
			PacketConn: conn,
			RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
				RelayAddress: net.IPv4(127, 0, 0, 1),
				Address:      "127.0.0.1",
			},
		}},
	})
	if err != nil {
		_ = conn.Close()
		t.Fatalf("启动本地 TURN 失败：%v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	servers := []ICEServer{{
		URLs:       []string{fmt.Sprintf("turn:127.0.0.1:%d?transport=udp", port)},
		Username:   user,
		Credential: pass,
	}}
	return servers, func() { _ = server.Close() }
}

func newPairWith(t *testing.T, ctx context.Context, opts Options) (*Peer, *Peer) {
	t.Helper()
	offerer, err := New(opts)
	if err != nil {
		t.Fatalf("建 offer 方失败：%v", err)
	}
	answerer, err := New(opts)
	if err != nil {
		_ = offerer.Close()
		t.Fatalf("建 answer 方失败：%v", err)
	}
	offerSDP, err := offerer.CreateOffer()
	if err != nil {
		t.Fatalf("生成 offer 失败：%v", err)
	}
	answerSDP, err := answerer.AcceptOffer(offerSDP)
	if err != nil {
		t.Fatalf("收 offer 失败：%v", err)
	}
	if err := offerer.AcceptAnswer(answerSDP); err != nil {
		t.Fatalf("收 answer 失败：%v", err)
	}
	if err := offerer.WaitOpen(ctx); err != nil {
		t.Fatalf("offer 方通道没打开：%v", err)
	}
	if err := answerer.WaitOpen(ctx); err != nil {
		t.Fatalf("answer 方通道没打开：%v", err)
	}
	return offerer, answerer
}

// 直连候选完全不可用时（relayOnly=true 相当于对称 NAT/防火墙把所有打洞路
// 都封了），两端仍能经 TURN 建立通道并传数据。同时验证 CandidateType 报 relay。
func TestTURNRelayCarriesDataWhenDirectUnavailable(t *testing.T) {
	servers, stop := startLocalTURN(t)
	defer stop()
	clean, relay := cleanICEServers(servers)
	if !relay {
		t.Fatal("本地 TURN 配置没被识别成中继")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	offerer, answerer := newPairWith(t, ctx, Options{ICEServers: clean, relayOnly: true})
	defer offerer.Close()
	defer answerer.Close()

	for name, peer := range map[string]*Peer{"offerer": offerer, "answerer": answerer} {
		if got := peer.CandidateType(); got != "relay" {
			t.Fatalf("%s 应报 relay，实际 %q", name, got)
		}
	}

	if err := offerer.Channel().SendText("经中继也能到"); err != nil {
		t.Fatalf("经中继发送失败：%v", err)
	}
	msg, err := answerer.nextMessage(ctx)
	if err != nil {
		t.Fatalf("经中继收消息失败：%v", err)
	}
	if !msg.IsString || string(msg.Data) != "经中继也能到" {
		t.Fatalf("经中继收到的内容不对：%q", string(msg.Data))
	}
}

// 能直连时，即使 ICE 配置同时带 TURN 候选，也要选直连候选对，不能因为
// 配了中继而把所有数据都绕去中继。
func TestDirectWinsWhenBothDirectAndRelayCandidatesAvailable(t *testing.T) {
	servers, stop := startLocalTURN(t)
	defer stop()
	clean, relay := cleanICEServers(servers)
	if !relay {
		t.Fatal("本地 TURN 配置没被识别成中继")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	offerer, answerer := newPairWith(t, ctx, Options{ICEServers: clean})
	defer offerer.Close()
	defer answerer.Close()

	if offerer.CandidateType() != "direct" || answerer.CandidateType() != "direct" {
		t.Fatalf("同时有直连和 TURN 候选时应优先直连：offerer=%q answerer=%q",
			offerer.CandidateType(), answerer.CandidateType())
	}
}
