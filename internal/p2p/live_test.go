//go:build live

package p2p

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 这条只用真环境跑：设 BAOZI_SIGNAL=<部署出来的 Worker 地址>，再
//
//	go test ./internal/p2p -tags live -run TestLiveSignal -timeout 90s
//
// 设 BAOZI_LIVE_RELAY=1 时强制只用 relay 候选，用来确认 coturn 真的在转发；
// 再设 BAOZI_LIVE_TURN_TRANSPORT=udp|tcp|tls 可只留某一种 TURN 传输来测穿透，
// 也可以用 udp+tcp 这种组合。
//
// 它会真的连一次部署的信令、真的打一次 STUN，把两个 PeerConnection
// 撮合到一起再传一个文件。跟单元测试的区别就是"全程走网络"。
func TestLiveSignal(t *testing.T) {
	base := os.Getenv("BAOZI_SIGNAL")
	if base == "" {
		t.Skip("没设 BAOZI_SIGNAL，跳过真机联调")
	}
	forceRelay := os.Getenv("BAOZI_LIVE_RELAY") == "1"
	transport := strings.ToLower(os.Getenv("BAOZI_LIVE_TURN_TRANSPORT"))
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	defer cancel()

	if err := Health(ctx, base); err != nil {
		t.Fatalf("信令服务探活失败：%v", err)
	}

	code := NewCode()
	t.Logf("本次短码：%s", code)

	// 源文件
	src := t.TempDir()
	payload := []byte("跨网直连，只走一次信令\n")
	if err := os.WriteFile(filepath.Join(src, "hello.txt"), payload, 0o644); err != nil {
		t.Fatalf("造文件失败：%v", err)
	}
	dst := t.TempDir()

	type res struct{ err error }
	recvDone := make(chan res, 1)

	// 接收方先连上，等着对方把 offer 递过来。
	go func() {
		sig, err := Dial(ctx, base, code, "receiver")
		if err != nil {
			t.Logf("接收方连信令失败：%v", err)
			recvDone <- res{err}
			return
		}
		t.Logf("接收方已连上信令，短码 %s", code)
		defer sig.Close()

		var offer string
		for {
			m, err := sig.Recv(ctx)
			if err != nil {
				t.Logf("接收方等 offer 时断了：%v", err)
				recvDone <- res{err}
				return
			}
			t.Logf("接收方收到信令消息：%s", m.Type)
			if m.Type == "offer" {
				offer = m.SDP
				break
			}
		}

		peer, err := New(liveOptions(t, ctx, base, code, "receiver", forceRelay, transport))
		if err != nil {
			recvDone <- res{err}
			return
		}
		defer peer.Close()

		t0 := time.Now()
		answer, err := peer.AcceptOffer(offer)
		if err != nil {
			recvDone <- res{err}
			return
		}
		t.Logf("接收方 AcceptOffer（含等候选）用时 %s", time.Since(t0).Round(time.Millisecond))
		if err := sig.Send(ctx, Msg{Type: "answer", SDP: answer}); err != nil {
			recvDone <- res{err}
			return
		}
		t1 := time.Now()
		if err := peer.WaitOpen(ctx); err != nil {
			recvDone <- res{err}
			return
		}
		t.Logf("接收方 WaitOpen 用时 %s", time.Since(t1).Round(time.Millisecond))
		if via := peer.CandidateType(); forceRelay && via != "relay" {
			recvDone <- res{fmt.Errorf("要求走中继，实际连接方式：%s", via)}
			return
		} else {
			t.Logf("接收方连接方式：%s", via)
		}

		paths, err := Receive(ctx, peer, dst, nil, nil)
		t.Logf("收到 %d 个文件：%v", len(paths), paths)
		recvDone <- res{err}
	}()

	// 给接收方一点时间挂上去，再开始发送。
	time.Sleep(2 * time.Second)

	sig, err := Dial(ctx, base, code, "sender")
	if err != nil {
		t.Fatalf("发送方连信令失败：%v", err)
	}
	defer sig.Close()

	for {
		m, err := sig.Recv(ctx)
		if err != nil {
			t.Fatalf("等对方时断了：%v", err)
		}
		if m.Type == "peer_joined" {
			break
		}
	}
	t.Log("对方已进入房间")

	peer, err := New(liveOptions(t, ctx, base, code, "sender", forceRelay, transport))
	if err != nil {
		t.Fatalf("建连接失败：%v", err)
	}
	defer peer.Close()

	t0 := time.Now()
	offer, err := peer.CreateOffer()
	if err != nil {
		t.Fatalf("生成 offer 失败：%v", err)
	}
	t.Logf("发送方 CreateOffer（含等候选）用时 %s", time.Since(t0).Round(time.Millisecond))
	if err := sig.Send(ctx, Msg{Type: "offer", SDP: offer}); err != nil {
		t.Fatalf("发 offer 失败：%v", err)
	}

	m, err := sig.Recv(ctx)
	if err != nil || m.Type != "answer" {
		t.Fatalf("没收 answer：%v（类型 %q）", err, m.Type)
	}
	if err := peer.AcceptAnswer(m.SDP); err != nil {
		t.Fatalf("收 answer 失败：%v", err)
	}
	t1 := time.Now()
	if err := peer.WaitOpen(ctx); err != nil {
		t.Fatalf("通道没打开：%v", err)
	}
	t.Logf("发送方 WaitOpen 用时 %s", time.Since(t1).Round(time.Millisecond))
	via := peer.CandidateType()
	if forceRelay && via != "relay" {
		t.Fatalf("要求走中继，实际连接方式：%s", via)
	} else {
		t.Logf("发送方连接方式：%s", via)
	}

	if err := Send(ctx, peer, []string{src}, "", nil); err != nil {
		t.Fatalf("发送失败：%v", err)
	}

	select {
	case r := <-recvDone:
		if r.err != nil {
			t.Fatalf("接收失败：%v", r.err)
		}
	case <-ctx.Done():
		t.Fatalf("接收超时")
	}

	got, err := os.ReadFile(filepath.Join(dst, filepath.Base(src), "hello.txt"))
	if err != nil {
		t.Fatalf("读回文件失败：%v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("内容不一致：%q", string(got))
	}
	t.Logf("真机联调通过：连接方式=%s，文件落地", via)
}

// liveOptions 走一遍生产 /ice（房间两端都在线时才能取）。没配 TURN 的
// 部署会拿到 STUN-only，配了则拿到 relay=true 的短期凭证。
func liveOptions(t *testing.T, ctx context.Context, base, code, role string, forceRelay bool, transport string) Options {
	t.Helper()
	cfg, err := FetchICE(ctx, base, code, role)
	if err != nil {
		t.Logf("%s 取 /ice 失败，退回默认 STUN：%v", role, err)
		return Options{}
	}
	t.Logf("%s 取到 ICE 配置：%d 组，relay=%v", role, len(cfg.Servers), cfg.Relay)
	if transport != "" {
		before := len(cfg.Servers)
		cfg.Servers = filterTURNTransport(cfg.Servers, transport)
		t.Logf("%s 只留 TURN %s：%d -> %d 组", role, transport, before, len(cfg.Servers))
	}
	return Options{ICEServers: cfg.Servers, relayOnly: forceRelay}
}

func filterTURNTransport(servers []ICEServer, transport string) []ICEServer {
	out := make([]ICEServer, 0, len(servers))
	for _, s := range servers {
		var urls []string
		for _, u := range s.URLs {
			low := strings.ToLower(u)
			kind := ""
			switch {
			case strings.HasPrefix(low, "turn:") && strings.Contains(low, "transport=udp"):
				kind = "udp"
			case strings.HasPrefix(low, "turn:") && strings.Contains(low, "transport=tcp"):
				kind = "tcp"
			case strings.HasPrefix(low, "turns:"):
				kind = "tls"
			}
			if kind != "" && strings.Contains("+"+transport+"+", "+"+kind+"+") {
				urls = append(urls, u)
			}
		}
		if len(urls) > 0 {
			s.URLs = urls
			out = append(out, s)
		}
	}
	return out
}
