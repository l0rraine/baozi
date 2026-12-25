package p2p

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

const (
	// DefaultSTUN 是 Cloudflare 的公共 STUN：只用来问"我在公网上长什么样"，
	// 免费且不限量，也不经手任何数据。
	DefaultSTUN = "stun:stun.cloudflare.com:3478"

	dataChannelLabel = "baozi"
	// gatherBudget 是等候选地址收集完的上限。STUN 正常 1 秒左右就回来了，
	// TURN 要分配中继地址、多个端口还会分别超时，所以给到 12 秒；
	// 到点不抛弃已收到的候选，直连候选不会因为中继慢而被拖住。
	gatherBudget = 12 * time.Second
)

// TURN 是中继兜底：两头都打不通（对称 NAT、公司网络）时，数据从这里转一手。
// 不填就不用，填了也只是"必要时才走"。
type TURN struct {
	URLs       []string
	Username   string
	Credential string
}

// Options 是建连参数。
type Options struct {
	STUN []string
	TURN *TURN
	// ICEServers 是信令服务签发的完整 ICE 配置（含短期 TURN 凭证），
	// 由 FetchICE 拿回来；与 STUN/TURN 可以同时用。TURN 不可用时留空。
	ICEServers []ICEServer
	// HostOnly 只收集本机地址，供测试里两个进程直连用，不打 STUN。
	HostOnly bool
	// relayOnly 强制只收中继候选；只给测试验证"直连打不通也能连"用。
	relayOnly bool
}

// Peer 是一条 WebRTC 连接 + 一条可靠有序的 DataChannel。
//
// 交换方式刻意做得最笨：**不用 trickle**。双方把候选地址收全了再塞进 SDP 一次性发过去，
// 于是信令上只有 offer 和 answer 两条消息，没有"候选先到、描述后到"的乱序要处理。
// 代价是多等一两秒，换来的是这套东西没有一处需要靠时序侥幸。
type Peer struct {
	pc  *webrtc.PeerConnection
	dc  *webrtc.DataChannel
	cfg Options
	// relay 表示这次连接配了可用的 TURN。失败文案要据此区分"网打不通"
	// 和"连中继也没走通"，不能让用户去查一个根本没配的中继。
	relay bool

	mu   sync.Mutex
	open bool

	openCh   chan struct{}
	openOnce sync.Once
	failCh   chan error
	failOnce sync.Once

	// msgs 从通道一建立就开始收消息，Receive 晚一点来也不会丢头几条。
	// 之前 OnMessage 是在 Receive 里才注册的：接收方 WaitOpen 返回后再挂回调，
	// 同一局域网里发送方这边立刻把 text/manifest 推出去，先到的控制帧会被
	// pion 丢掉（handler 为 nil 直接 return），接收端只看到后面的数据块，报
	// "还没收到文件清单就先来了数据"。
	msgs chan webrtc.DataChannelMessage
	// done 在 Close 时关闭：接收方取消后回调可能正堵在 msgs 上，有关闭信号才退得出来。
	done     chan struct{}
	doneOnce sync.Once
}

// New 建一条连接。offer 方和 answer 方都要先调它。
func New(o Options) (*Peer, error) {
	if len(o.STUN) == 0 && len(o.ICEServers) == 0 && o.TURN == nil && !o.HostOnly {
		o.STUN = []string{DefaultSTUN}
	}

	cfg := webrtc.Configuration{}
	for _, s := range o.STUN {
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{URLs: []string{s}})
	}
	if o.TURN != nil && len(o.TURN.URLs) > 0 {
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{
			URLs:       o.TURN.URLs,
			Username:   o.TURN.Username,
			Credential: o.TURN.Credential,
		})
	}
	for _, s := range o.ICEServers {
		if len(s.URLs) == 0 {
			continue
		}
		cfg.ICEServers = append(cfg.ICEServers, webrtc.ICEServer{
			URLs:           s.URLs,
			Username:       s.Username,
			Credential:     s.Credential,
			CredentialType: webrtc.ICECredentialTypePassword,
		})
	}

	if o.relayOnly {
		cfg.ICETransportPolicy = webrtc.ICETransportPolicyRelay
	}
	pc, err := webrtc.NewPeerConnection(cfg)
	if err != nil {
		return nil, fmt.Errorf("建 WebRTC 连接失败：%w", err)
	}

	p := &Peer{
		pc:     pc,
		cfg:    o,
		openCh: make(chan struct{}),
		failCh: make(chan error, 1),
		msgs:   make(chan webrtc.DataChannelMessage, 256),
		done:   make(chan struct{}),
		relay:  (o.TURN != nil && len(o.TURN.URLs) > 0 && o.TURN.Username != "" && o.TURN.Credential != "") || usableRelay(o.ICEServers),
	}

	// answer 方不主动建通道，靠这个回调拿到对面开的那条。
	pc.OnDataChannel(func(dc *webrtc.DataChannel) { p.attach(dc) })

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			// 通道的 open 才是真的能发数据，这里只做失败上报。
		case webrtc.PeerConnectionStateFailed:
			p.fail(connectionFailed(p.relay))
		case webrtc.PeerConnectionStateClosed:
			p.fail(errors.New("连接已关闭"))
		}
	})

	return p, nil
}

func connectionFailed(haveRelay bool) error {
	if haveRelay {
		return errors.New("连接失败：直连和中继都没走通（网络或防火墙拦了）")
	}
	return errors.New("直连失败：两端网络没打通（对称 NAT 或防火墙），且没有可用的中继")
}

func (p *Peer) attach(dc *webrtc.DataChannel) {
	p.mu.Lock()
	p.dc = dc
	p.mu.Unlock()

	// 一挂上通道就接消息，不等 Receive 来注册。缓冲 256 帧，接收慢时靠它顶住。
	dc.OnMessage(func(m webrtc.DataChannelMessage) {
		select {
		case p.msgs <- m:
		case <-p.done:
		}
	})

	dc.OnOpen(func() {
		p.mu.Lock()
		p.open = true
		p.mu.Unlock()
		p.openOnce.Do(func() { close(p.openCh) })
	})
	dc.OnClose(func() { p.fail(errors.New("数据通道已关闭")) })
	dc.OnError(func(err error) {
		p.fail(fmt.Errorf("数据通道出错：%w", err))
	})
}

func (p *Peer) fail(err error) {
	p.failOnce.Do(func() {
		select {
		case p.failCh <- err:
		default:
		}
	})
}

// CreateOffer 建通道、生成本端描述。返回的 SDP 已经带上了收集到的候选地址。
func (p *Peer) CreateOffer() (string, error) {
	dc, err := p.pc.CreateDataChannel(dataChannelLabel, nil)
	if err != nil {
		return "", fmt.Errorf("建数据通道失败：%w", err)
	}
	p.attach(dc)

	offer, err := p.pc.CreateOffer(nil)
	if err != nil {
		return "", fmt.Errorf("生成 offer 失败：%w", err)
	}
	if err := p.pc.SetLocalDescription(offer); err != nil {
		return "", fmt.Errorf("设置本地描述失败：%w", err)
	}
	waitGather(p.pc)

	local := p.pc.LocalDescription()
	if local == nil {
		return "", errors.New("拿不到本地描述")
	}
	return local.SDP, nil
}

// AcceptOffer 收下对面的 offer，回一个 answer。
func (p *Peer) AcceptOffer(sdp string) (string, error) {
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  sdp,
	}); err != nil {
		return "", fmt.Errorf("对方发来的 offer 用不了：%w", err)
	}
	answer, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return "", fmt.Errorf("生成 answer 失败：%w", err)
	}
	if err := p.pc.SetLocalDescription(answer); err != nil {
		return "", fmt.Errorf("设置本地描述失败：%w", err)
	}
	waitGather(p.pc)

	local := p.pc.LocalDescription()
	if local == nil {
		return "", errors.New("拿不到本地描述")
	}
	return local.SDP, nil
}

// AcceptAnswer 收下对面的 answer，连接进入握手。
func (p *Peer) AcceptAnswer(sdp string) error {
	if err := p.pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  sdp,
	}); err != nil {
		return fmt.Errorf("对方发来的 answer 用不了：%w", err)
	}
	return nil
}

// WaitOpen 等通道真正打开（可以发数据了）。
func (p *Peer) WaitOpen(ctx context.Context) error {
	select {
	case <-p.openCh:
		return nil
	case err := <-p.failCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// nextMessage 优先处理已经排队的帧。对方可能在发完结束帧或回执后立即关闭通道。
func (p *Peer) nextMessage(ctx context.Context) (webrtc.DataChannelMessage, error) {
	if err := ctx.Err(); err != nil {
		return webrtc.DataChannelMessage{}, err
	}
	select {
	case m := <-p.msgs:
		return m, nil
	case <-ctx.Done():
		return webrtc.DataChannelMessage{}, ctx.Err()
	case <-p.done:
		return webrtc.DataChannelMessage{}, errors.New("连接已关闭")
	case err := <-p.failCh:
		// 关闭与最后一帧同时到达时，让剩余数据先出队。
		select {
		case m := <-p.msgs:
			p.failCh <- err
			return m, nil
		default:
			return webrtc.DataChannelMessage{}, err
		}
	}
}

// Channel 是那条数据通道。WaitOpen 之后才有效。
func (p *Peer) Channel() *webrtc.DataChannel {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dc
}

// CandidateType 报告本次连接用的是哪一类候选（host / srflx / relay）。
// 连上后用它是为了在界面上诚实地说明"数据有没有绕道中继"。
func (p *Peer) CandidateType() string {
	stats := p.pc.GetStats()
	candidates := map[string]webrtc.ICECandidateStats{}
	var pairs []webrtc.ICECandidatePairStats
	for _, s := range stats {
		switch v := s.(type) {
		case webrtc.ICECandidateStats:
			candidates[v.ID] = v
		case webrtc.ICECandidatePairStats:
			pairs = append(pairs, v)
		}
	}
	relay := false
	for _, pair := range pairs {
		// 只认真正被选中、已成功的候选对。别的候选对成功过不代表数据走它。
		if !pair.Nominated || pair.State != webrtc.StatsICECandidatePairStateSucceeded {
			continue
		}
		local, lok := candidates[pair.LocalCandidateID]
		remote, rok := candidates[pair.RemoteCandidateID]
		if !lok || !rok {
			continue
		}
		if local.CandidateType != webrtc.ICECandidateTypeRelay &&
			remote.CandidateType != webrtc.ICECandidateTypeRelay {
			return "direct"
		}
		relay = true
	}
	if relay {
		return "relay"
	}
	return "direct"
}

// Close 拆掉这条连接。对端会收到通道关闭。
func (p *Peer) Close() error {
	if p == nil || p.pc == nil {
		return nil
	}
	p.doneOnce.Do(func() { close(p.done) })
	return p.pc.Close()
}

// waitGather 等候选收集完，最多等 gatherBudget；到点不抛弃已收集的部分。
func waitGather(pc *webrtc.PeerConnection) {
	done := webrtc.GatheringCompletePromise(pc)
	select {
	case <-done:
	case <-time.After(gatherBudget):
	}
}
