package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"baozi/internal/config"
	"baozi/internal/p2p"
	"baozi/internal/share"
	"baozi/internal/win"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 跨网互传：和局域网那条路并列的第二套通道。
//
// 分工很明确——
//   - 局域网（share.go）：开个 HTTP 服务，对方浏览器打开就能下，简单、零配置；
//   - 跨网（这里）：WebRTC 打洞直连，两端各跑一个 Baozi，靠一个 6 位短码配对。
//
// 两条路的共同点：都只做"我发你收"，都不经手云盘；不同点是跨网那条
// 需要一个信令服务帮忙交换一次 SDP（Cloudflare Worker，免费额度足够）。

type p2pStage int

const (
	p2pIdle     p2pStage = iota // 没在跑
	p2pWaiting                  // 连上信令了，等对方进来
	p2pLinking                  // 两边都在了，交换 SDP 中
	p2pTransfer                 // 正在传
	p2pDone                     // 传完
	p2pFailed                   // 出错
)

// linkTimeout 是"等对方"/"交换描述"这两个阶段的死线。
// 打洞本身很快，卡住基本是网络不允许，等久了没意义。
const linkTimeout = 5 * time.Minute

// netShare 装跨网这一半的全部状态。
// 后台 goroutine 改它，视图读它，所以每处访问都得过锁。
type netShare struct {
	mu sync.Mutex

	stage p2pStage
	role  string // sender / receiver
	code  string // 本次的短码（局域网和跨网用的是同一个码）
	// channel 是这次实际走通的通道："lan" = 局域网 HTTP 直取，"p2p" = 信令配对后
	// WebRTC 直连。接收方是**先探局域网、探不到才走跨网**，所以这个值在
	// 连上的那一刻才定下来；发送方由用户选的方式决定。
	channel string
	dir     string // 接收方落盘的目录
	prog    p2p.Progress
	note    string // 出错原因，或者"传完了"这类结论
	via     string // direct / relay：数据有没有绕道中继

	// text 是这次顺带要发出去的一段文本；gotText 是收到的那段。
	// 文本不落盘——它就是拿来复制的，铺开成界面上的一个框更顺手。
	text    string
	gotText string

	// lan 是跨网发送时顺手开的局域网旁路（同一个短码）。
	//
	// 两台机器在同一个 WiFi 下是最常见的情形，而这条路上公网信令纯属绕远：
	// 接收方会先做局域网发现，命中就直接 HTTP 取。信令只留给真的跨网的场景。
	// 它起不来（端口被占、网卡选错）不影响跨网，字段为 nil 就退回纯信令。
	lan *share.Session

	cancel context.CancelFunc
	win    *shareWindow

	// stopped 记"这一轮已经被用户收掉了"。
	//
	// 取消是异步的：ctx 被 cancel 之后，后台 goroutine 里阻塞的 Recv 才醒过来，
	// 醒来看到的错误是 context.Canceled。要是照常走 fail，界面会从"已取消"翻成
	// 一条红色失败，用户以为是自己点错了。所以取消之后所有失败一律不再上屏。
	stopped atomic.Bool

	// 下面两个只在视图线程里读写，不跨 goroutine。
	joinCode  string
	lastPaint time.Time
}

// netSnap 是一次性拷出来的截面：视图只读它，不边读边被后台改。
type netSnap struct {
	stage   p2pStage
	role    string // sender / receiver
	code    string
	channel string // lan / p2p
	prog    p2p.Progress
	note    string
	via     string
}

func (n *netShare) snapshot() netSnap {
	n.mu.Lock()
	defer n.mu.Unlock()
	return netSnap{
		stage:   n.stage,
		role:    n.role,
		code:    n.code,
		channel: n.channel,
		prog:    n.prog,
		note:    n.note,
		via:     n.via,
	}
}

// set 改状态并请求重绘。progress 回调很密（每 32KB 一次），所以这里限流，
// 免得把 UI 线程刷爆——文件再大，界面也只需要一秒几次。
func (n *netShare) set(fn func()) {
	n.mu.Lock()
	fn()
	n.mu.Unlock()
	n.paint(false)
}

func (n *netShare) paint(force bool) {
	if n.win == nil || n.win.win == nil {
		return
	}
	if !force && time.Since(n.lastPaint) < 150*time.Millisecond {
		return
	}
	n.lastPaint = time.Now()
	n.win.win.Update(func() {})
}

func (n *netShare) fail(err error) {
	if err == nil || n.stopped.Load() {
		return
	}
	n.closeLAN()
	n.set(func() {
		n.stage = p2pFailed
		n.note = err.Error()
	})
	log.Printf("跨网互传失败: %v", err)
}

func (n *netShare) finish(note string) {
	n.closeLAN()
	n.set(func() {
		n.stage = p2pDone
		n.note = note
	})
}

// closeLAN 收掉跨网发送顺手开的局域网旁路。
// 传完就关：看不见的监听服务不该在用户以为"已经结束"之后还开着。
func (n *netShare) closeLAN() {
	n.mu.Lock()
	lan := n.lan
	n.lan = nil
	n.mu.Unlock()
	if lan != nil {
		_ = lan.Stop()
	}
}

// lanReady 报告局域网旁路是否在跑，供界面说清"同网不用等信令"。
func (n *netShare) lanReady() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lan != nil
}

func (n *netShare) onProgress(p p2p.Progress) {
	n.mu.Lock()
	n.prog = p
	n.mu.Unlock()
	n.paint(false)
}

// setText 是 p2p 收到文本帧时的回调：文本一落地就叫界面重绘。
func (n *netShare) setText(t string) {
	n.mu.Lock()
	n.gotText = t
	n.mu.Unlock()
	n.paint(true)
}

// saveDir 读接收目录。dir 会在选目录的回调里被别的 goroutine 写，读也得过锁。
func (n *netShare) saveDir() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dir
}

func (n *netShare) got() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.gotText
}

// reset 把上一次的痕迹清干净，供"再来一次"用。
func (n *netShare) reset() {
	n.closeLAN()
	n.set(func() {
		n.stage = p2pIdle
		n.code = ""
		n.dir = ""
		n.prog = p2p.Progress{}
		n.note = ""
		n.via = ""
		n.text = ""
		n.gotText = ""
	})
}

func (n *netShare) stop() {
	n.endRound()
	n.closeLAN()
}

// endRound 结束这一轮，并把之后到达的失败静音。
//
// 取消和"已经传完"是同一件事从这里走的：后台 goroutine 里阻塞的 Recv 会因为
// ctx 被 cancel 而返回 context.Canceled，那时候再报一次失败就是自相矛盾。
func (n *netShare) endRound() {
	n.stopped.Store(true)
	n.mu.Lock()
	cancel := n.cancel
	n.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// lanSession 读当前这条局域网旁路（可能已被关掉）。
func (n *netShare) lanSession() *share.Session {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lan
}

// watchLAN 盯着局域网旁路上的回执：对方从那条路取完了，这一轮就算结束，
// 不该再挂在信令上等一个永远不会进来的对端。
func (n *netShare) watchLAN(ctx context.Context, lan *share.Session) {
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if lan.AckedAt().IsZero() || n.stopped.Load() {
				continue
			}
			n.finish("对方已经从局域网里取走了，这次没走跨网")
			n.endRound()
			return
		}
	}
}

// startSend 是发送方入口：生成短码、连信令、等对方输码。
func (s *shareWindow) startSend() {
	items := s.list()
	text := strings.TrimSpace(s.textDraft)
	if len(items) == 0 && text == "" {
		s.status = "还没选要发的东西：点上面的「添加文件」「添加文件夹」或「发一段文本」"
		s.win.Update(func() {})
		return
	}
	base := s.signalBase()
	if base == "" {
		s.status = "先填信令服务地址（部署 signal 目录里的 Worker）"
		s.win.Update(func() {})
		return
	}

	if s.net == nil {
		s.net = &netShare{win: s}
	}
	s.net.stop()
	n := s.net

	paths := make([]string, 0, len(items))
	for _, it := range items {
		paths = append(paths, it.Path)
	}

	ctx, cancel := context.WithCancel(context.Background())
	// 码先生成、先上屏：它不依赖信令，用户要能马上看见并念给对方。
	// 但状态行不能说"等它输进来"——此刻还在握手，说等对方是骗人的。
	code := p2p.NewCode()

	// 顺手开一条局域网旁路，用同一个码。
	//
	// 两台机器在同一个 WiFi 下是最常见的情形：接收方输码后会先做局域网发现，
	// 命中就直接 HTTP 取，一秒都不用等信令。信令只是"真的不在一个网里"时的兜底。
	// 起不来不算错（端口被占、网卡选错），跨网那条路本来就不依赖它。
	lan := s.startLAN(code, items, text)

	n.set(func() {
		n.stopped.Store(false)
		n.cancel = cancel
		n.role = "sender"
		n.code = code
		n.stage = p2pWaiting
		n.note = "正在连信令服务…"
		n.prog = p2p.Progress{}
		n.via = ""
		n.text = text
		n.gotText = ""
		n.lan = lan
	})
	n.paint(true)

	go n.send(ctx, base, paths, text, code)
}

// startLAN 给跨网发送起一条局域网旁路。失败返回 nil：跨网不依赖它。
func (s *shareWindow) startLAN(code string, items []share.Item, text string) *share.Session {
	ttl := time.Duration(s.ttlMinutes()) * time.Minute
	sess, err := share.StartWithCode(s.app.cfg.Share.Bind, ttl, code)
	if err != nil {
		log.Printf("跨网发送时开局域网旁路失败（不影响跨网）: %v", err)
		return nil
	}
	for _, it := range items {
		sess.Add(it.Path)
	}
	if text != "" {
		sess.SetText(text)
	}
	return sess
}

// startLANBridge 给「局域网方式」的发送顺手连一条后台信令通道，返回收掉它的函数。
//
// 为什么局域网发送也要连信令：接收方只有一个短码输入框，流程固定是「先探局域网、
// 探不到就走跨网信令」。不连信令的话，接收方只要局域网发现没成功（UDP 被防火墙
// 拦、多网卡广播发歪、不在同一网段），就会进信令房间干等一个永远不会来的 offer，
// 界面卡在「已进信令房间，等待」直到五分钟超时——用户看到的就是"信令也没走通"。
// 后台用同一个短码进房间以后，那条统一的接收流程对两种发送方式都成立：
// 局域网通就走 HTTP 直取，不通就走 WebRTC；纯浏览器接收不会用到这条通道。
//
// 只交换一次连接信息，对方没进信令房间时这条连接不碰文件。失败不影响局域网本身。
func (s *shareWindow) startLANBridge(sess *share.Session) func() {
	base := strings.TrimSpace(s.signalBase())
	if base == "" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go runLANBridge(ctx, base, sess)
	return cancel
}

// lanGone 判断这次局域网共享是不是已经结束（到期 / 输错熔断 / 对方从局域网取走）。
func lanGone(sess *share.Session) bool {
	return sess.Expired() || sess.Breached() || !sess.AckedAt().IsZero()
}

func runLANBridge(ctx context.Context, base string, sess *share.Session) {
	attempts := 0
	for {
		if ctx.Err() != nil || lanGone(sess) {
			return
		}
		done, err := bridgeSend(ctx, base, sess)
		if done || ctx.Err() != nil || lanGone(sess) {
			return
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("局域网发送的后台信令通道：%v", err)
		}
		attempts++
		delay := 5 * time.Second
		if attempts >= 2 {
			delay = 20 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// bridgeSend 连一次信令：等接收方进房间 → 交换 offer/answer → 把共享内容推过去。
// done=true 表示已经传完；共享结束（到期/取消/已被局域网取走）按失败返回，由
// 外层根据 lanGone / ctx 收尾。
func bridgeSend(ctx context.Context, base string, sess *share.Session) (bool, error) {
	code := sess.Token()
	bctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 盯着局域网状态：对方从 HTTP 那边取走了、或者链接到期/熔断，就立刻拆掉
	// 信令连接，不能让后台一直挂着一间空房间。
	go func() {
		t := time.NewTicker(300 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-bctx.Done():
				return
			case <-t.C:
				if lanGone(sess) {
					cancel()
					return
				}
			}
		}
	}()

	sig, err := p2p.Dial(bctx, base, code, "sender")
	if err != nil {
		return false, err
	}
	defer sig.Close()

	// 等接收方进信令房间。不套 5 分钟死线：链接有效期内对方什么时候来都得接住。
	for {
		m, err := sig.Recv(bctx)
		if err != nil {
			return false, err
		}
		if m.Type == "peer_joined" {
			break
		}
	}

	peer, err := p2p.New(linkOptions(bctx, base, code, "sender"))
	if err != nil {
		return false, err
	}
	defer peer.Close()

	offer, err := peer.CreateOffer()
	if err != nil {
		return false, err
	}
	if err := sig.Send(bctx, p2p.Msg{Type: "offer", SDP: offer}); err != nil {
		return false, fmt.Errorf("发连接信息失败：%w", err)
	}

	linkCtx, cancelLink := context.WithTimeout(bctx, linkTimeout)
	defer cancelLink()
	for {
		m, err := sig.Recv(linkCtx)
		if err != nil {
			return false, err
		}
		switch m.Type {
		case "answer":
			if err := peer.AcceptAnswer(m.SDP); err != nil {
				return false, err
			}
		case "peer_left":
			return false, errors.New("对方中途离开了")
		default:
			continue
		}
		break
	}
	if err := peer.WaitOpen(linkCtx); err != nil {
		return false, err
	}

	// 传的那一刻再读清单：共享期间用户还能继续往列表里加东西。
	items := sess.Items()
	paths := make([]string, 0, len(items))
	for _, it := range items {
		paths = append(paths, it.Path)
	}
	if err := p2p.Send(bctx, peer, paths, sess.Text(), nil); err != nil {
		return false, err
	}
	return true, nil
}

// linkOptions 取本次连接的 ICE 配置（含短期 TURN 凭证）。取不到不算致命：
// 退回默认 STUN 只试直连，界面会按实际结果报"没有可用的中继"。
func linkOptions(ctx context.Context, base, code, role string) p2p.Options {
	cfg, err := p2p.FetchICE(ctx, base, code, role)
	if err != nil {
		log.Printf("跨网互传取中继配置失败（这次只试直连）: %v", err)
		return p2p.Options{}
	}
	return p2p.Options{ICEServers: cfg.Servers}
}

// linkUpNote 是连上后的状态行。via 来自选中候选对，中继不能写成直连。
func linkUpNote(via, action string) string {
	if via == "relay" {
		return "经中继已建立连接，开始" + action
	}
	return "直连已建立，开始" + action
}

// startRecv 是接收方入口：只认一个短码，通道不用选。
//
// 先在同一局域网里问一声有没有人认这个码：有就直接 HTTP 取（最快，也不依赖
// 任何服务器）；没有才走跨网信令。用户输的码是同一个 —— 这就是"短码统一"的
// 落地方式：不用先知道对方用的是哪条路。
func (s *shareWindow) startRecv() {
	if s.net == nil {
		s.net = &netShare{win: s}
	}
	code := share.NormalizeCode(s.net.joinCode)
	if !share.Valid(code) {
		s.status = fmt.Sprintf("短码是 %d 位，现在填了 %d 位", share.CodeLen, len(code))
		s.win.Update(func() {})
		return
	}
	if s.net.dir == "" {
		// 正常路径到不了这儿：点「开始接收」时已经把目录问好了。留着兜底，
		// 免得哪条路径漏了弹框、文件最后落到进程当前目录去。
		s.status = "没有选保存位置，这次没收"
		s.win.Update(func() {})
		return
	}
	// 输入框里留下规整后的形态：用户回头看一眼就知道自己输的是哪 6 位。
	if s.net.joinCode != code {
		s.net.joinCode = code
	}

	s.net.stop()
	n := s.net
	ctx, cancel := context.WithCancel(context.Background())
	n.set(func() {
		n.stopped.Store(false)
		n.cancel = cancel
		n.role = "receiver"
		n.code = code
		n.stage = p2pWaiting
		n.channel = ""
		n.note = "正在局域网里找这个短码"
		n.prog = p2p.Progress{}
		n.via = ""
	})
	n.paint(true)

	go n.recvAuto(ctx, code, n.dir)
}

// recvAuto 是接收方的总入口：局域网优先，探不到再落到跨网。
func (n *netShare) recvAuto(ctx context.Context, code, dir string) {
	peers, _ := share.Discover(ctx, code, 1200*time.Millisecond)
	if ctx.Err() != nil {
		return
	}
	if len(peers) > 0 {
		peer := peers[0]
		n.set(func() {
			n.channel = "lan"
			n.stage = p2pTransfer
			n.note = "局域网里找到了（" + peer.IP + "），正在取文件"
		})
		paths, err := share.Pull(ctx, peer, code, dir, n.onLANProgress, n.setText)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			// 先回一声"取到了"。发送方可能正挂在信令上等"对方进来"，
			// 不告诉它一声，它要干等到五分钟超时——局域网明明已经把活干完了。
			if aerr := share.Ack(ctx, peer, code); aerr != nil {
				log.Printf("局域网回执没发出去（不影响接收）: %v", aerr)
			}
			n.finish(lanDoneNote(paths, n.got() != "", dir))
			return
		}
		// 找到了却取不回来（对方刚好停了共享、防火墙掐了连接）：不就地报死，
		// 再试一次跨网 —— 对面要是同时也开着信令，这条路还能成。
		n.set(func() {
			n.channel = ""
			n.note = "局域网取失败（" + err.Error() + "），改走跨网"
		})
	} else {
		n.set(func() {
			n.channel = "p2p"
			n.stage = p2pLinking
			n.note = "局域网里没找到，正在连跨网信令…"
		})
	}
	n.recvP2P(ctx, code, dir)
}

// onLANProgress 把局域网拉取的进度搬到同一个字段上，界面不用分两套画法。
func (n *netShare) onLANProgress(p share.Progress) {
	n.mu.Lock()
	n.prog = p2p.Progress{Done: p.Done, Total: p.Total, File: p.File}
	n.mu.Unlock()
	n.paint(false)
}

func lanDoneNote(saved []string, gotText bool, dir string) string {
	switch {
	case gotText && len(saved) > 0:
		return fmt.Sprintf("收到 1 段文本和 %d 项，已存到 %s", len(saved), dir)
	case gotText:
		return "收到一段文本，可以直接复制"
	case len(saved) > 0:
		return fmt.Sprintf("收到 %d 项，已存到 %s", len(saved), dir)
	}
	return "对方发完了，但没收到任何内容"
}

// send 是发送方的整条流水线：等对方 → 出 offer → 收 answer → 传文本和文件。
func (n *netShare) send(ctx context.Context, base string, paths []string, text, code string) {
	// 局域网旁路已经开着了：有人在上面取走东西就结束这一轮，别白等信令。
	if lan := n.lanSession(); lan != nil {
		go n.watchLAN(ctx, lan)
	}

	sig, err := p2p.Dial(ctx, base, code, "sender")
	if err != nil {
		n.fail(err)
		return
	}
	defer sig.Close()

	// 进了房间才轮到"等对方"。这两句话不能省：握手在慢网络上要十几秒，
	// 期间状态行一直写"等它输进来"会让人以为对面已经把码敲进去了。
	n.set(func() {
		n.note = "短码已就绪，把这 6 位给对方"
	})

	linkCtx, cancelLink := context.WithTimeout(ctx, linkTimeout)
	defer cancelLink()

	// 先等对方进来。没人进来之前发 offer 也没地方送。
	for {
		m, err := sig.Recv(linkCtx)
		if err != nil {
			n.fail(waitErr(ctx, linkCtx, err, "没有对方进这个房间"))
			return
		}
		if m.Type == "peer_joined" {
			break
		}
	}

	n.set(func() {
		n.stage = p2pLinking
		n.note = "对方已进入房间，正在建立连接（直连优先，必要时自动走中继）"
	})

	peer, err := p2p.New(linkOptions(linkCtx, base, code, "sender"))
	if err != nil {
		n.fail(err)
		return
	}
	defer peer.Close()

	offer, err := peer.CreateOffer()
	if err != nil {
		n.fail(err)
		return
	}
	if err := sig.Send(ctx, p2p.Msg{Type: "offer", SDP: offer}); err != nil {
		n.fail(fmt.Errorf("发连接信息失败：%w", err))
		return
	}

	for {
		m, err := sig.Recv(linkCtx)
		if err != nil {
			n.fail(fmt.Errorf("交换连接信息失败：%w", err))
			return
		}
		switch m.Type {
		case "answer":
			if err := peer.AcceptAnswer(m.SDP); err != nil {
				n.fail(err)
				return
			}
		case "peer_left":
			n.fail(fmt.Errorf("对方中途离开了"))
			return
		default:
			continue
		}
		break
	}

	if err := peer.WaitOpen(linkCtx); err != nil {
		n.fail(fmt.Errorf("跨网连接没建立起来：%w", err))
		return
	}
	via := peer.CandidateType()
	n.set(func() {
		n.stage = p2pTransfer
		n.via = via
		n.note = linkUpNote(via, "发送")
	})

	if err := p2p.Send(ctx, peer, paths, text, n.onProgress); err != nil {
		n.fail(err)
		return
	}
	if text != "" && len(paths) > 0 {
		n.finish(fmt.Sprintf("对方已确认收到 1 段文本和 %d 项文件", len(paths)))
	} else if text != "" {
		n.finish("文本已送达，对方在界面上能直接复制")
	} else {
		n.finish(fmt.Sprintf("对方已确认收到 %d 项", len(paths)))
	}
}

// recvP2P 是跨网那一段：等 offer → 回 answer → 收文件。
// 走到这里时局域网已经试过了（见 recvAuto），所以失败信息都点明"跨网"，
// 用户不会误以为是自己码输错了。
func (n *netShare) recvP2P(ctx context.Context, code, dir string) {
	sig, err := p2p.Dial(ctx, n.win.signalBase(), code, "receiver")
	if err != nil {
		n.fail(fmt.Errorf("跨网没连上：%w", err))
		return
	}
	defer sig.Close()

	n.set(func() {
		n.note = "已进信令房间，等对方发连接信息"
	})

	linkCtx, cancelLink := context.WithTimeout(ctx, linkTimeout)
	defer cancelLink()

	var offer string
	for {
		m, err := sig.Recv(linkCtx)
		if err != nil {
			n.fail(waitErr(ctx, linkCtx, err, "没等到对方的连接信息"))
			return
		}
		if m.Type == "offer" {
			offer = m.SDP
			break
		}
	}

	n.set(func() {
		n.stage = p2pLinking
		n.note = "收到对方的连接信息，正在应答"
	})

	peer, err := p2p.New(linkOptions(linkCtx, n.win.signalBase(), code, "receiver"))
	if err != nil {
		n.fail(err)
		return
	}
	defer peer.Close()

	answer, err := peer.AcceptOffer(offer)
	if err != nil {
		n.fail(err)
		return
	}
	if err := sig.Send(ctx, p2p.Msg{Type: "answer", SDP: answer}); err != nil {
		n.fail(fmt.Errorf("跨网回连接信息失败：%w", err))
		return
	}
	n.set(func() {
		n.note = "已回复，正在建立连接（直连优先，必要时自动走中继）"
	})

	if err := peer.WaitOpen(linkCtx); err != nil {
		n.fail(fmt.Errorf("跨网连接没建立起来：%w", err))
		return
	}
	via := peer.CandidateType()
	n.set(func() {
		n.stage = p2pTransfer
		n.via = via
		n.note = linkUpNote(via, "接收")
	})

	paths, err := p2p.Receive(ctx, peer, dir, n.setText, n.onProgress)
	if err != nil {
		n.fail(fmt.Errorf("跨网接收中断：%w", err))
		return
	}
	switch {
	case n.got() != "" && len(paths) > 0:
		n.finish(fmt.Sprintf("收到 1 段文本和 %d 个文件，文件已存到 %s", len(paths), dir))
	case n.got() != "":
		n.finish("收到一段文本，可以直接复制")
	case len(paths) > 0:
		n.finish(fmt.Sprintf("收到 %d 个文件，已存到 %s", len(paths), dir))
	default:
		n.finish("对方发完了，但没收到任何内容")
	}
}

// signalPanel 是信令服务那一行，收在「高级」里：填一次，以后都记在配置里。
func (s *shareWindow) signalPanel(c *ui.Context, t *ui.Theme) {
	if !s.signalLoaded {
		s.signalInput = s.signalBase()
		s.signalLoaded = true
	}
	ui.Text(c, "信令服务").FontSize(12).TextColor(t.TextMuted)
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.TextInput(c, &s.signalInput).Grow(1).SingleLine()
		if ui.Button(c, "保存").Clicked() {
			s.app.cfg.Share.Signal = strings.TrimSpace(s.signalInput)
			if s.app.cfgPath != "" {
				if err := config.Save(s.app.cfg, s.app.cfgPath); err != nil {
					s.status = "保存信令地址失败：" + err.Error()
					log.Printf("保存信令地址: %v", err)
				} else {
					s.status = "信令地址已保存"
				}
			}
			s.refresh()
		}
		if ui.Button(c, "测试").Disabled(s.signalTest == signalTesting).Clicked() {
			go s.testSignal()
		}
	})
	ui.Text(c, "信令只交换连接信息并签发短期中继凭证；能直连就直连，打不通自动走 TURN，文件不经过信令服务").
		FontSize(11).TextColor(t.TextMuted)
	s.signalResult(c, t)
}

// 「测试」有几种结果。测试中也要占一格，否则点了按钮到出结果之间是空白，
// 用户会以为按钮没反应、再点两下。
const (
	signalIdle = iota
	signalTesting
	signalOK
	signalBad
)

// signalResult 把测试结果摆在信令行下面：一个色点 + 一句人话（成功还带耗时）。
// 不做 toast：这东西要能一直在，用户回头看一眼就知道上次测的是什么、什么时候。
func (s *shareWindow) signalResult(c *ui.Context, t *ui.Theme) {
	if s.signalMsg == "" {
		return
	}
	color, mark := t.TextMuted, "○"
	switch s.signalTest {
	case signalOK:
		color, mark = t.Accent, "●"
	case signalBad:
		color, mark = t.Danger, "●"
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, mark).FontSize(11).TextColor(color)
		ui.Text(c, s.signalMsg).FontSize(12).TextColor(color).Grow(1)
	})
}

func (s *shareWindow) testSignal() {
	base := strings.TrimSpace(s.app.cfg.Share.Signal)
	if base == "" {
		base = strings.TrimSpace(s.signalInput)
	}
	if base == "" {
		s.win.Update(func() {
			s.signalTest = signalBad
			s.signalMsg = "还没有填信令地址"
		})
		return
	}
	// 先亮"正在测"，再去连。这个顺序不能反：连不上时要等十几秒，
	// 期间界面上必须已经有动静。
	//
	// 15 秒不是随便给的：大陆到 Cloudflare 的 TLS 握手实测要 2–13 秒，
	// 卡 8 秒会把"慢"误判成"不通"，用户就会去改一个本来没问题的地址。
	s.win.Update(func() {
		s.signalTest = signalTesting
		s.signalMsg = "正在测 " + base + " …"
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	err := p2p.Health(ctx, base)
	cost := time.Since(start).Round(time.Millisecond)

	s.win.Update(func() {
		if err != nil {
			s.signalTest = signalBad
			s.signalMsg = "连不上 " + base + "：" + err.Error()
			s.status = "信令服务连不上"
			return
		}
		s.signalTest = signalOK
		s.signalMsg = fmt.Sprintf("%s 能用，%s 就有回应", base, cost)
		s.status = "信令服务可用"
	})
}

// p2pFlow 画跨网这条路「正在跑 / 刚跑完」的样子。发送方和接收方共用：
// 发送方多一块「短码 + 链接 + 二维码」，接收方只有进度和结论。
// 按钮一律不在页面里——都在底栏那个固定位置，省得每块内容自带一套。
func (s *shareWindow) p2pFlow(c *ui.Context, t *ui.Theme, sn netSnap) {
	if sn.role == "sender" && sn.code != "" {
		pageURL := ""
		if base := strings.TrimRight(s.signalBase(), "/"); base != "" {
			pageURL = base + "/r?code=" + sn.code
		}
		if pageURL != "" {
			s.ensureQR(pageURL)
		}
		ui.Row(c).Gap(20).AlignItems(ui.Start).Children(func() {
			if s.qr != nil && pageURL != "" {
				ui.Column(c).Padding(8).Radius(10).Background(ui.RGB(255, 255, 255)).Children(func() {
					ui.Image(c, s.qr).Size(140, 140)
				})
			}
			ui.Column(c).Grow(1).Gap(8).Children(func() {
				ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "短码").FontSize(fsBody).TextColor(t.TextMuted)
					ui.Text(c, formatShareCode(sn.code)).FontSize(28).Bold()
					if ui.Button(c, s.copyLabel(c, sn.code, "复制", "已复制")).Clicked() {
						mygo.Clipboard.WriteText(sn.code)
						s.status = "短码已复制"
						s.markCopied(sn.code)
						s.refresh()
					}
				})
				if pageURL != "" {
					s.copyBox(c, t, pageURL, "复制链接", "链接已复制")
					s.tip(c, t, "手机扫码，或把链接发给对方——浏览器打开就能收，不用装 Baozi", false)
				}
				if s.net.lanReady() {
					// 这条不是装饰：用户选了"跨网"，多半以为必须过服务器。
					// 同一 WiFi 下其实是直取本机，说清楚能省掉一半的等待和猜疑。
					s.tip(c, t, "同一局域网里的设备输这 6 位会直连本机，不经过任何服务器", true)
				} else {
					s.tip(c, t, "装了 Baozi 的一方也可以直接输这 6 位短码", true)
				}
			})
		})
		if len(s.list()) > 0 {
			// 跨网发送一旦开始，清单就已经作为快照读走，中途不允许增删。
			s.itemsBlock(c, t, "正在发送", "", false)
		}
	}

	switch sn.stage {
	case p2pWaiting, p2pLinking, p2pTransfer:
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c)
			ui.Text(c, sn.note).FontSize(12).TextColor(t.TextMuted).Grow(1).SingleLine()
			// 走通的通道要说出来：局域网直取和跨网直连，快慢和代价都不一样。
			if sn.channel == "lan" {
				ui.Badge(c, "局域网")
			} else if sn.via != "" {
				ui.Badge(c, viaLabel(sn.via))
			}
		})
		if sn.stage == p2pTransfer {
			ratio := 0.0
			if sn.prog.Total > 0 {
				ratio = float64(sn.prog.Done) / float64(sn.prog.Total)
			}
			ui.Progress(c, ratio).WidthPercent(100)
			ui.Text(c, fmt.Sprintf("%s / %s　%s",
				humanSize(sn.prog.Done), humanSize(sn.prog.Total), shortName(sn.prog.File))).
				FontSize(fsCaption).TextColor(t.TextMuted).SingleLine()
		}
	case p2pDone, p2pFailed:
		color := t.Text
		if sn.stage == p2pFailed {
			color = t.Danger
		}
		ui.Text(c, sn.note).FontSize(13).TextColor(color)
		switch {
		case sn.channel == "lan":
			ui.Text(c, "这条是局域网直取的，没经过任何服务器").FontSize(11).TextColor(t.TextMuted)
		case sn.via != "":
			ui.Text(c, "本条连接方式："+viaLabel(sn.via)).FontSize(11).TextColor(t.TextMuted)
		}
		// 收完最想干的事就是去看一眼：给个入口，别让人再去开资源管理器找。
		if sn.role == "receiver" && sn.stage == p2pDone {
			if dir := s.net.saveDir(); dir != "" {
				ui.Row(c).Children(func() {
					if ui.Button(c, "打开保存位置").Clicked() {
						if err := mygo.Shell.OpenPath(dir); err != nil {
							s.status = "打开失败：" + err.Error()
						}
						s.refresh()
					}
				})
			}
		}
		// 收到的文本直接铺开：它存在的意义就是被复制走，塞进文件里没道理。
		if text := s.net.got(); text != "" {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "收到的文本").FontSize(12).TextColor(t.TextMuted)
				if ui.Button(c, s.copyLabel(c, text, "复制文本", "已复制")).Clicked() {
					mygo.Clipboard.WriteText(text)
					s.status = "文本已复制"
					s.markCopied(text)
					s.refresh()
				}
				ui.Text(c, fmt.Sprintf("%d 个字符", len([]rune(text)))).
					FontSize(11).TextColor(t.TextMuted)
			})
			// 只读：要改也是在对方那边改，这里只负责看和复制。
			shown := text
			ui.TextArea(c, &shown).Height(96).FontSize(12).ReadOnly(true)
		}
	}
}

// pickDirThenRecv 是接收方的入口：先问存哪儿，选好了才真正开始连。
// 顺序反过来的话，用户点了"开始接收"却不知道文件会落到哪，还得回头找那个目录开关。
//
// 对话框默认落在上次存过的目录（config.Share.RecvDir）：常收东西的人多半
// 一直用同一个文件夹，每次都要重新点进目录树太烦。
func (s *shareWindow) pickDirThenRecv() {
	defer s.pickingDir.Store(false)
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      s.win,
		Title:       "选择接收保存位置",
		ButtonLabel: "存到这里",
		Directory:   true,
		DefaultPath: s.lastRecvDir(),
	})
	if err != nil {
		s.win.Update(func() { s.status = "选目录失败：" + err.Error() })
		return
	}
	if len(paths) == 0 {
		// 取消了就别进"等对方"的状态，把话说明白。
		s.win.Update(func() { s.status = "没有选保存位置，这次没收" })
		return
	}
	dir := paths[0]
	s.net.set(func() { s.net.dir = dir })
	s.rememberRecvDir(dir)
	s.startRecv()
}

// lastRecvDir 是目录对话框的默认位置：上次存过的目录，第一次用就给「下载」。
// 给个具体目录总比让对话框落在上次浏览的某个莫名其妙的文件夹里好。
func (s *shareWindow) lastRecvDir() string {
	if s.app != nil && s.app.cfg.Share.RecvDir != "" {
		return s.app.cfg.Share.RecvDir
	}
	return win.Downloads()
}

// rememberRecvDir 把这次选的目录记进配置，下次弹框直接落在那儿。
// 配置在别处也被读（界面线程），所以改动放进 Update 里，和界面一条线程。
func (s *shareWindow) rememberRecvDir(dir string) {
	if s.app == nil {
		return
	}
	s.win.Update(func() {
		s.app.cfg.Share.RecvDir = dir
		if s.app.cfgPath == "" {
			return
		}
		if err := config.Save(s.app.cfg, s.app.cfgPath); err != nil {
			log.Printf("保存接收目录: %v", err)
		}
	})
}

// sumSize 把待发的条目加起来，给"要发多少"用。
func sumSize(items []share.Item) int64 {
	var n int64
	for _, it := range items {
		n += it.Size
	}
	return n
}

// waitErr 把"等人"阶段收到的错误翻成人话。
//
// 这两个阶段（等对方进房间、等对方发连接信息）最容易超时，而超时被原样抛出来
// 是一句 "context deadline exceeded"——用户只会以为是网络坏了，反复重启。
// 实际上九成是短码输错、两边信令地址不同、或者对方压根没点开始。
func waitErr(outer, link context.Context, err error, what string) error {
	if errors.Is(link.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("等了 %d 分钟%s：先确认对方输的短码就是这 6 位，再看两边的信令地址是否一样",
			int(linkTimeout.Minutes()), what)
	}
	if outer.Err() != nil {
		return err // 用户取消：上层已经处理过，别翻译成故障
	}
	return fmt.Errorf("%s（%w）", what, err)
}

// viaLabel 把候选类型翻成人话：direct 是两端打洞直连，relay 是绕了一趟中继。
func viaLabel(v string) string {
	switch v {
	case "direct":
		return "直连"
	case "relay":
		return "经中继"
	}
	return v
}

// shortName 只留文件名，进度那行不显示整条路径。
func shortName(p string) string {
	if p == "" {
		return ""
	}
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// signalBase 是当前该用的信令地址：配置里填过就用它，没填过就用内置默认。
// 空串只在用户把它删干净之后才可能出现，那时界面上会提示去填。
func (s *shareWindow) signalBase() string {
	if v := strings.TrimSpace(s.app.cfg.Share.Signal); v != "" {
		return v
	}
	return config.DefaultSignal
}
