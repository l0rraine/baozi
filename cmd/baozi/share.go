package main

import (
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"baozi/internal/config"
	"baozi/internal/share"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

// shareWindow 是"文件互传"的入口：点「开始共享」后开一个局域网 HTTP 服务，
// 生成一条带有效期的临时链接（默认 1 小时，到点自动失效）。
// 只发不收：对方用浏览器打开就能下载，没有任何上传通道。
type shareWindow struct {
	app     *application
	win     *mygo.Window
	session *share.Session
	// glass 是和面板、设置窗同一套的自绘玻璃（mygo 的 Vibrancy 在 Win10 上
	// 对 noRedirect 窗口没有视觉作用，那个窗口一直是纯色底）。
	glass *subGlass

	qrURL string
	qr    *ui.Bitmap

	// 网卡下拉：labels/values 一一对应，values 是要绑的 IPv4（"" = 全部网卡）。
	labels  []string
	values  []string
	bindSel string

	// pending 是"还没点开始共享"时先攒着的条目：先挑文件，再生成链接。
	pending []share.Item

	// mode 是顶层那一页：发出去 / 收进来（见 shareSend / shareRecv）。
	// 原来这里是「局域网 / 跨网」两个页签——那是传输技术，不是用户要做的事。
	mode int
	// way 是发送方式：局域网链接（对方免安装）还是跨网直传（双方都装 Baozi）。
	// 只在发送页、且没在跑的时候可选。
	way int
	// advOpen 是底部「高级」折叠：网卡、有效期、信令服务都是设一次就不动的
	// 东西，默认收起，不跟二维码抢最上面的位置。
	advOpen bool
	// pick 是这一屏装的是哪种东西：文件 / 文件夹 / 一段文本，三选一。
	// 三种混着发看着灵活，实际是两套逻辑压在同一个链接上（打包 zip 还是
	// 当文本显示），对方打开时不知道该下载还是先看。
	pick int
	// copiedText / copiedAt 让复制按钮就地变「已复制」，1.5 秒后自己变回来。
	copiedText string
	copiedAt   time.Time
	// net 是跨网那一半的状态机，见 share_p2p.go。
	net *netShare
	// lanStop 收掉"局域网方式"后台搭的那条信令通道（见 startLANBridge）。
	lanStop func()
	// signalInput 是信令地址输入框绑的值；loaded 保证只从配置里灌一次，
	// 别把用户正在输入的内容冲掉。
	signalInput  string
	signalLoaded bool
	// signalTest / signalMsg 是「测试」按钮的结果，就地显示在按钮下面一行。
	// 早先只写进 status，而 status 在底栏——跨网这页连底栏都收掉了，
	// 于是"点了测试"跟"什么都没发生"在界面上是同一件事。
	signalTest int
	signalMsg  string

	// textDraft 是"顺手发一段文本"的输入框。文本跟文件一样是互传的一等公民：
	// 一条命令、一串地址、一份口令，存成 txt 再让对方去找文件就没意思了。
	textDraft string

	status string

	// pickingDir 防连点：目录选择框是异步的，第二次点击别再弹一个。
	pickingDir atomic.Bool

	// prevMode 用于切到「接收」页时自动聚焦短码输入框。
	prevMode  int
	joinInput ui.Handle
}

// ttlChoices 是链接有效期可选项，默认 1 小时。
var ttlChoices = []struct {
	Label   string
	Minutes int
}{
	{"10 分钟", 10},
	{"30 分钟", 30},
	{"1 小时", 60},
	{"2 小时", 120},
	{"8 小时", 480},
	{"24 小时", 1440},
}

// ttlMinutes 当前选中的有效期（分钟）。配置里没值时按 60 走。
func (s *shareWindow) ttlMinutes() int {
	if m := s.app.cfg.Share.TTLMinutes; m > 0 {
		return m
	}
	return 60
}

func ttlLabel(minutes int) string {
	for _, c := range ttlChoices {
		if c.Minutes == minutes {
			return c.Label
		}
	}
	return fmt.Sprintf("%d 分钟", minutes)
}

func newShareWindow(a *application) *shareWindow {
	s := &shareWindow{app: a}
	s.win = mygo.NewWindow(mygo.WindowOptions{
		Title:             "Baozi 文件互传",
		Width:             760,
		Height:            680,
		Hidden:            true,
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true,
		Transparent:       true,
		CornerRadius:      0,
		MinWidth:          640,
		MinHeight:         520,
		Content:           ui.View(s.view),
	})
	s.glass = a.newSubGlass(s.win, "互传")
	// 同设置窗：投影层得跟着窗口走，否则拖完原地留一个带直角的空框。
	installShadowFollower(s.win, s.glass)
	s.win.OnResize(func() {
		if s.glass == nil {
			return
		}
		// 尺寸变了底图必须整张重烘；缩放期间先收起投影（每帧重画 layered 位图
		// 是缩放卡顿的老来源），停手后由 view 里的 refreshShadow 补回来。
		s.glass.hideShadow()
		if !s.glass.pane.visible || !s.glass.pane.hostShown {
			return
		}
		s.glass.refresh(true)
	})
	s.win.OnClose(func(e *mygo.CloseEvent) {
		// 退出流程里必须放行，否则 mygo 的 Quit 会因为"窗口不肯关"被整体取消。
		if s.app.quitting.Load() {
			return
		}
		e.PreventDefault()
		if s.glass != nil {
			s.glass.hide()
		}
		s.win.Hide()
	})
	return s
}

func (a *application) openSettings() {
	if a.settings != nil {
		a.settings.show()
	}
}

func (a *application) openShare() {
	if a.share != nil {
		a.share.show()
	}
}

func (s *shareWindow) show() {
	// 每次打开都重新枚举网卡（用户可能刚插网线/连了 WiFi）。
	s.labels, s.values = bindOptions()
	// 不再一打开就开服务：分享是一次性的，要用户自己点「生成链接」。
	// 底图先烘、窗口再显示、投影最后上 —— 和设置窗同一个理由，见那边注释。
	if s.glass != nil {
		installShadowFollower(s.win, s.glass)
		s.glass.show()
		s.glass.refresh(true)
	}
	// 藏着的窗口上先跑一帧：底图和内容都就位了再 Show，不会先露一个透明空框。
	s.win.Update(func() {})
	s.win.Show()
	s.win.Focus()
	if s.glass != nil {
		s.glass.refresh(true)
		s.glass.refreshShadow()
	}
}

// list 是当前要分享的条目：已经开始共享就以会话里的为准，否则是攒着的候选。
func (s *shareWindow) list() []share.Item {
	if s.session != nil {
		return s.session.Items()
	}
	return s.pending
}

// bindOptions 生成"绑定网卡"的下拉项：第一项永远是全部网卡。
func bindOptions() (labels, values []string) {
	labels = []string{"全部网卡（默认）"}
	values = []string{""}
	for _, b := range share.Bindings() {
		name := b.Name
		if b.Virtual {
			name += "·虚拟"
		}
		labels = append(labels, fmt.Sprintf("%s · %s", name, b.IP))
		values = append(values, b.IP)
	}
	return labels, values
}

// applyBind 记住新网卡并重启会话（换端口、换访问码，旧链接立即失效）。
func (s *shareWindow) applyBind(bind string) {
	s.app.cfg.Share.Bind = bind
	if s.app.cfgPath != "" {
		if err := config.Save(s.app.cfg, s.app.cfgPath); err != nil {
			log.Printf("保存网卡设置: %v", err)
		}
	}
	restart := s.session != nil
	go s.win.Update(func() {
		if restart {
			s.stop()
			s.start()
			s.status = "已切换网卡，链接和访问码都换新了"
			return
		}
		s.status = "已切换网卡，下次开始共享生效"
	})
}

// start 生成一条新的临时链接（只发不收，有有效期，到点自动失效）。
func (s *shareWindow) start() {
	ttl := time.Duration(s.ttlMinutes()) * time.Minute
	sess, err := share.Start(s.app.cfg.Share.Bind, ttl)
	if err != nil {
		s.status = "启动共享失败：" + err.Error()
		log.Printf("启动文件互传: %v", err)
		return
	}
	s.session = sess
	for _, it := range s.pending {
		sess.Add(it.Path)
	}
	// 文本跟文件一起走这条链接：对方打开页面就能看见、能复制，不用下个 txt 再打开。
	if text := strings.TrimSpace(s.textDraft); text != "" {
		sess.SetText(text)
		s.textDraft = ""
	}
	s.pending = nil
	s.qrURL = ""
	s.qr = nil
	// 同一个短码顺手在信令服务里占个位：装了 Baozi 的接收方局域网发现不通时
	// 会自动落到跨网那一步，没有这条后台通道它就只能干等。
	if s.lanStop != nil {
		s.lanStop()
	}
	s.lanStop = s.startLANBridge(sess)
	s.status = fmt.Sprintf("链接已生成，%s 后自动失效", ttlLabel(s.ttlMinutes()))
	log.Printf("文件互传已开启: %s（有效期 %s）", sess.URL(), ttlLabel(s.ttlMinutes()))
}

func (s *shareWindow) stop() {
	if s.lanStop != nil {
		s.lanStop()
		s.lanStop = nil
	}
	if s.session == nil {
		return
	}
	if err := s.session.Stop(); err != nil {
		log.Printf("停止共享: %v", err)
	}
	s.session = nil
	s.qrURL = ""
	s.qr = nil
	// 条目已经进了那个会话，随它一起没了；这一屏回到"还没选东西"。
	s.pick = pickNone
	s.status = "已停止共享"
}

func (s *shareWindow) view(c *ui.Context) {
	// 和面板同一套判断：玻璃的明暗跟壁纸走（见 main.go 的 view）。
	if s.app != nil && s.app.frost != nil {
		th := ui.LightTheme()
		if s.app.deskDark {
			th = ui.DarkTheme()
		}
		th.Background = ui.Transparent
		c.SetTheme(th)
	}
	t := c.Theme()
	// 和面板同一套字体，切窗口时不换字形。
	usePanelFont(t)
	c.Root().Background(ui.Transparent)
	// 兜底：这一帧还没有底图就补烘一次（有了就不动）；投影层同理，少了它
	// 底图弧外那块桌面色就会裸露成"方角"。
	if s.glass != nil {
		if s.glass.bitmap() == nil {
			s.glass.refresh(true)
		}
		if !s.glass.shadowShown() {
			s.glass.refreshShadow()
		}
	}

	ui.Column(c).Fill().Children(func() {
		// 最底层：和面板、设置窗同一套的自绘玻璃（圆角、边框、逐像素 alpha）。
		if s.glass != nil {
			s.glass.drawBitmap(c)
		}
		pw, ph := float32(760), float32(680)
		if s.glass != nil {
			pw, ph = s.glass.dipSize()
		}
		over := false
		// 内容放进 Overlay，压在底图上面：Absolute 的底图是**后绘制**的（z 序按
		// 添加顺序定），直接平铺在同一层会把它下面所有内容盖住。
		ui.Overlay(c, func() {
			page := ui.Column(c).Absolute().Left(0).Top(0).Size(pw, ph).
				Radius(float32(glassClipRadius)).Clip().
				Background(settingsCanvas(t))
			// 整窗都是拖入落点：从资源管理器拖文件/文件夹进来，等于点了对应的
			// 「添加文件 / 添加文件夹」。落点必须挂在内容这一层（Overlay 里的
			// 内容列），挂在外层 Column 上不在命中链里，drop 找不着它。
			// 先读拖放结果再建子节点，这一帧就能看见新列表。
			dropped := page.DroppedFiles()
			over = page.FileDragOver()
			if len(dropped) > 0 {
				s.dropPaths(dropped)
			}
			page.Children(func() {
				s.body(c, t)
			})
		})
		if over {
			ui.Overlay(c, func() {
				s.dropOverlay(c, t, pw, ph)
			})
		}
	})
}

// ---- 顶层两页：发出去 / 收进来 ----

// 用户打开这个窗口时想的是「我要把东西发出去」或者「我要收东西」，而不是
// 「我要走局域网还是走跨网」——后者是传输技术，降级成发送页里的一行选择。
const (
	shareSend = iota
	shareRecv
)

// ---- 发送方式 ----

const (
	// wayLAN：本机开一个临时 HTTP 服务，对方用浏览器打开链接就能下载，免安装。
	wayLAN = iota
	// wayP2P：WebRTC 打洞直连，两端都要跑 Baozi，靠 6 位短码配对。
	wayP2P
)

// ---- 要发的东西：三种，互斥 ----

const (
	// pickNone：还没选，区块里只有三个入口和一句说明。
	pickNone = iota
	// pickFiles：一批文件（可多选）。
	pickFiles
	// pickFolders：一批文件夹（可多选，对方那里打包成 zip）。
	pickFolders
	// pickText：一段文本，直接显示在对方页面上。
	pickText
)

// pickName 是这种东西的名字，用来拼提示语。
func pickName(pick int) string {
	switch pick {
	case pickFiles:
		return "文件"
	case pickFolders:
		return "文件夹"
	case pickText:
		return "文本"
	}
	return "东西"
}

// body 是窗口的全部内容：顶栏 + 分页 + 正文 + 高级 + 底栏。
//
// 全窗只有一条主线：上面选「发还是收」，中间那块随状态换内容，底下一条固定的
// 操作栏。原来这里是两个页签（局域网 / 跨网），各自一整套按钮和文件列表——
// 同一个「添加文件」在两个页签出现在两个不同位置，用户换页之后要重新学一遍。
func (s *shareWindow) body(c *ui.Context, t *ui.Theme) {
	s.ensureNet()
	// 不带 DragWindow()：见 settings.go 同处的说明，拖动交给 subdrag.go。
	ui.Row(c).Padding(16, 24, 12, 24).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Text(c, "文件互传").FontSize(fsWindow).Bold()
			ui.Text(c, s.hint()).FontSize(fsCaption).TextColor(t.TextMuted).SingleLine()
		})
		if ui.Button(c, "关闭").Radius(8).Clicked() {
			if s.win != nil {
				s.win.Hide()
			}
			if s.glass != nil {
				s.glass.hide()
			}
		}
	})
	ui.Row(c).Padding(0, 24).Children(func() {
		ui.Tabs(c, &s.mode, "发送", "接收")
	})
	if s.mode != s.prevMode {
		s.prevMode = s.mode
		if s.mode == shareRecv && s.win != nil {
			s.win.Update(func() { s.joinInput.Focus() })
		}
	}
	ui.Divider(c)

	ui.Scroll(c).Grow(1).Children(func() {
		ui.Column(c).Padding(22, 20).Gap(16).Children(func() {
			if s.mode == shareRecv {
				s.recvPage(c, t)
				return
			}
			s.sendPage(c, t)
		})
	})

	s.advancedPanel(c, t)
	ui.Divider(c)
	s.footer(c, t)
}

// hint 是顶栏那行说明：只说当前这页/这一步在干什么，一句说完，不铺垫。
// 跨网那条路有阶段，说明就跟着阶段走——"等对方"和"正在传"不该是同一句话。
func (s *shareWindow) hint() string {
	if sn := s.netStage(); sn.role != "" {
		switch sn.stage {
		case p2pWaiting:
			if sn.role == "receiver" {
				return "正在找这个短码：先在同一局域网里问，找不到再走跨网"
			}
			return "短码已生成，等对方输进来就开始建连"
		case p2pLinking:
			if sn.channel == "lan" {
				return "局域网里找到了，正在取文件清单"
			}
			return "正在建立跨网连接：直连优先，打不通自动走中继"
		case p2pTransfer:
			if sn.channel == "lan" {
				return "正在从局域网里那台机器上取，不经过任何服务器"
			}
			if sn.via == "relay" {
				if sn.role == "receiver" {
					return "正在经中继接收"
				}
				return "正在经中继发送"
			}
			if sn.role == "receiver" {
				return "正在直连接收"
			}
			return "正在直连发送"
		case p2pDone:
			return "这次传完了"
		case p2pFailed:
			return "这次没成，原因在下面"
		}
	}
	switch {
	case s.session != nil:
		return "短码和链接都好了：浏览器打开链接能下，装了 Baozi 的输这 6 位码也能收"
	case s.mode == shareRecv:
		return "输对方的短码就行：先在局域网里找，找不到会自动改走跨网"
	case s.way == wayP2P:
		return "跨网互传：两端各跑一个 Baozi，直连优先、打不通自动走中继，文件不经过云盘"
	default:
		return "局域网直连，不经过云端；浏览器打开链接能下，装了 Baozi 的输码也能收"
	}
}

// sendPage 是发送页。三块内容长在同一个位置上：选东西 → 生成 → 正在分享。
// 换状态只换这一块，不动窗口骨架：不新开区块，也不换页。
func (s *shareWindow) sendPage(c *ui.Context, t *ui.Theme) {
	if s.session != nil {
		s.lanActive(c, t)
		return
	}
	if sn := s.net.snapshot(); sn.role == "sender" && sn.stage != p2pIdle {
		s.p2pFlow(c, t, sn)
		return
	}
	s.sendIdle(c, t)
}

// sendIdle 是「还没开始发」：先定怎么发，再说发什么，主按钮固定在底栏。
func (s *shareWindow) sendIdle(c *ui.Context, t *ui.Theme) {
	s.wayPicker(c, t)
	s.pickBlock(c, t)
}

// pickBlock 是「要发的东西」：三个入口并排，下面就是选中的那一种。
//
// 三个入口原本分在两处——「添加文件 / 添加文件夹」在底栏，「顺带发一段文本」
// 在正文里当折叠项，等于把同一件事（发什么）拆成两个地方找。现在它们并排
// 站在一起，就在标题下面，跟底栏的「生成链接」也没有关系了。
func (s *shareWindow) pickBlock(c *ui.Context, t *ui.Theme) {
	text := strings.TrimSpace(s.textDraft)
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "要发的东西").FontSize(fsLead).Bold()
			switch {
			case s.pick == pickText && text != "":
				ui.Text(c, fmt.Sprintf("%d 字", len([]rune(text)))).
					FontSize(fsCaption).TextColor(t.TextMuted)
			case len(s.pending) > 0:
				ui.Text(c, fmt.Sprintf("%d 项 · %s", len(s.pending), humanSize(sumSize(s.pending)))).
					FontSize(fsCaption).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			if len(s.pending) > 0 {
				if ui.Button(c, "清空").Clicked() {
					s.pending = nil
					s.pick = pickNone
					s.status = "已清空待发列表"
					s.refresh()
				}
			}
		})
		modeBtn := func(label string, active bool) ui.Element {
			b := ui.Button(c, label).Radius(8)
			if active {
				b.TextColor(t.Text).Background(t.Accent.Alpha(0.18)).
					BorderWidth(1).BorderColor(t.Accent.Alpha(0.5))
			}
			return b
		}
		ui.Row(c).Gap(8).Children(func() {
			if modeBtn("添加文件", s.pick == pickFiles).Clicked() {
				go s.pickFiles()
			}
			if modeBtn("添加文件夹", s.pick == pickFolders).Clicked() {
				go s.pickFolder()
			}
			if modeBtn("发一段文本", s.pick == pickText).Clicked() {
				s.startText()
			}
		})

		switch s.pick {
		case pickText:
			ui.TextArea(c, &s.textDraft).Height(96).FontSize(fsBody).
				Placeholder("贴一条命令、一个地址、一段口令…… 对方在页面里点一下就复制走了")
		case pickFiles, pickFolders:
			for _, it := range s.pending {
				s.itemRow(c, t, it, true)
			}
		default:
			ui.Text(c, "选择文件、文件夹或一段文本；也可直接将文件拖入窗口。").
				FontSize(fsBody).TextColor(t.TextMuted)
		}
	})
}

// startText 切到「发一段文本」。和文件、文件夹互斥：原来攒的条目让位，
// 并且明说是"移出去了"——不然用户会以为文本只是"顺带"的，文件照样发。
func (s *shareWindow) startText() {
	if s.pick == pickText {
		return
	}
	n := len(s.pending)
	s.pending = nil
	s.pick = pickText
	if n > 0 {
		s.status = fmt.Sprintf("已换成发文本，原来那 %d 项移出去了", n)
	} else {
		s.status = ""
	}
	s.refresh()
}

// wayPicker 是「怎么发」：两张并排的卡片，一个图标一句话，选中的那张描强调色、
// 垫一层淡淡同色底。
//
// 之前这里是一个分段条：字号 12、高 25、夹在文件清单和一行灰字之间，和旁边的
// 「移除」按钮一个量级 —— 可它是整页最要紧的一处选择（直接决定对方要不要装
// Baozi）。现在给它自己的标题、自己的图标、两倍多的点击面积，并挪到最上面：
// 进窗口先回答「这次怎么发」，再往下才是发什么。
func (s *shareWindow) wayPicker(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Gap(8).Children(func() {
		ui.Text(c, "怎么发").FontSize(fsLead).Bold()
		ui.Row(c).WidthPercent(100).Gap(10).Children(func() {
			s.wayCard(c, t, wayLAN, glyphLan, "局域网", "对方免安装", "浏览器直接下")
			s.wayCard(c, t, wayP2P, glyphWan, "跨网", "双方都装 Baozi", "直连优先 · 中继兜底")
		})
		ui.Text(c, s.wayHint()).FontSize(fsCaption).TextColor(t.TextMuted)
	})
}

// wayCard 是 wayPicker 里的一张卡。整张卡可点：卡片上没有一个单独的"选它"
// 按钮，因为这一层就只有两个选项，点哪儿都是选它。
//
// 卡片都带 Shrink(1)：窄窗口（640）下两卡并排装不下时，让它们一起缩、
// 副标题走省略号，而不是把右边那张顶出窗口外。
func (s *shareWindow) wayCard(c *ui.Context, t *ui.Theme, w int, ic *ui.SVG, title, sub, note string) {
	on := s.way == w
	bg, border := settingsCard(t), t.Border.Alpha(0.45)
	iconBg, iconFg := t.Surface, t.TextMuted
	if on {
		bg, border = t.Accent.Alpha(0.14), t.Accent.Alpha(0.5)
		iconBg, iconFg = t.Accent, t.AccentText
	}
	row := ui.Row(c).Grow(1).Shrink(1).Height(64).Padding(11, 13).Gap(11).
		AlignItems(ui.Center).Radius(12).Background(bg).
		BorderWidth(1).BorderColor(border).
		Cursor(ui.CursorPointer).
		OnClick(func() {
			if s.way == w {
				return
			}
			s.way = w
			s.status = ""
			s.refresh()
		})
	// 悬停只给没选中的那张加一点点浅底：选中的那张已经被强调色标出来了，
	// 再跟着鼠标变色反而会让人以为"点下去会取消选中"。
	if !on && row.Hovered() {
		row.Background(t.SurfaceHover)
	}
	row.Children(func() {
		ui.Row(c).Width(36).Height(36).Shrink(0).Radius(10).Background(iconBg).
			Justify(ui.Center).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, ic).FontSize(18).TextColor(iconFg)
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(1).Children(func() {
				ui.Text(c, title).FontSize(15).Bold().SingleLine()
				if on {
					ui.Text(c, "✓ 已选").FontSize(10).TextColor(t.Accent).Shrink(0)
				}
			})
			ui.Text(c, sub+" · "+note).FontSize(11).TextColor(t.TextMuted).SingleLine()
		})
	})
}

// wayHint 是当前发送方式的一句取舍说明。两种方式的真实差别只有一个：
// 对方要不要在自己机器上装 Baozi。
//
// 卡片上已经写了各自的一句话，这行只补卡片放不下的那半句（zip 打包、
// 打不通怎么办），不再重复"对方免安装""双方都装"。
func (s *shareWindow) wayHint() string {
	if s.way == wayP2P {
		return "先打洞直连，打不通自动走 TURN 中继，文件经加密中转、不落任何服务器"
	}
	return "文件夹自动打包成 zip，浏览器打开链接就能下"
}

// recvPage 是接收页：只要一样东西——对方的短码。
//
// 码只有一个，通道不用选：Baozi 会先在同一局域网里找这个码（找到就直取，
// 最快也不用任何服务器），找不到再走跨网。对方如果压根没装 Baozi、只发了
// 一条局域网链接，那就用浏览器打开，不用来这页。
//
// 存哪儿也不在这页问：点「开始接收」的时候才弹目录选择（默认上次存过的
// 那个）。页面上先摆一个存盘目录，用户就得先想"放哪、要不要改"，
// 而他此刻只想着一件事——把对方报的那 6 位填进来。
func (s *shareWindow) recvPage(c *ui.Context, t *ui.Theme) {
	if sn := s.net.snapshot(); sn.role == "receiver" && sn.stage != p2pIdle {
		s.p2pFlow(c, t, sn)
		return
	}
	if s.net.joinCode != "" {
		// 只留短码字符集里的，顺手转小写：手输容易带空格和大写。
		if clean := share.NormalizeCode(s.net.joinCode); clean != s.net.joinCode {
			s.net.joinCode = clean
		}
	}
	typed := len(share.NormalizeCode(s.net.joinCode))

	// 码是这页唯一的主角：给它一张自己的卡片，别让它在空白页面上飘着。
	ui.Column(c).Background(settingsCard(t)).Radius(10).Padding(18).Gap(10).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("对方的 %d 位短码", share.CodeLen)).
				FontSize(fsBody).TextColor(t.TextMuted).Grow(1)
			// 差几位一目了然，省得对着输入框数。
			if typed > 0 {
				ui.Text(c, fmt.Sprintf("%d / %d", typed, share.CodeLen)).FontSize(fsCaption).
					TextColor(t.TextMuted)
			}
		})
		ui.TextInput(c, &s.net.joinCode).Bind(&s.joinInput).FontSize(24).SingleLine().Width(260).
			Placeholder("k7m2xq")
		ui.Text(c, "粘贴时自动忽略空格与无效字符，不区分大小写").
			FontSize(fsCaption).TextColor(t.TextMuted)
	})
	s.tip(c, t, "对方只发了局域网链接的话，用浏览器打开那条链接就行", true)
}

// lanActive 是已生成链接的样子：二维码和访问码占中心，文件清单降到下面。
func (s *shareWindow) lanActive(c *ui.Context, t *ui.Theme) {
	// 倒计时每秒重绘一次（c.After 只请求下一帧）。
	c.After(time.Second)

	url := s.session.URL()
	if s.session.Breached() {
		ui.Text(c, "短码连续输错太多次，共享已自动停止（防止被在线穷举）。"+
			"底栏的「重新生成链接」会换一个新的短码。").FontSize(12).TextColor(t.Danger)
	}
	s.ensureQR(url)

	ui.Row(c).Gap(20).AlignItems(ui.Start).Children(func() {
		// 二维码在左、短码在右：多数人拿手机是扫的，先看见码。
		// 二维码本体是白底黑点，统一用白底衬框，深色模式下也不会像灰框套白块。
		if s.qr != nil {
			ui.Column(c).Padding(8).Radius(10).Background(ui.RGB(255, 255, 255)).Children(func() {
				ui.Image(c, s.qr).Size(140, 140)
			})
		}
		ui.Column(c).Grow(1).Gap(8).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "短码").FontSize(fsBody).TextColor(t.TextMuted)
				ui.Text(c, formatShareCode(s.session.Token())).FontSize(28).Bold()
				if ui.Button(c, s.copyLabel(c, s.session.Token(), "复制", "已复制")).Clicked() {
					mygo.Clipboard.WriteText(s.session.Token())
					s.status = "短码已复制"
					s.markCopied(s.session.Token())
					s.refresh()
				}
				ui.Text(c, fmt.Sprintf("%s 后失效（%s）",
					remainText(s.session.Remaining()),
					s.session.ExpiresAt().Format("15:04"))).
					FontSize(fsCaption).TextColor(t.TextMuted).Grow(1).TextAlign(ui.End)
			})
			s.copyBox(c, t, url, "复制链接", "链接已复制")
			s.tip(c, t, fmt.Sprintf("装了 Baozi 的一方输这 %d 位码直接收，别的设备扫码或开链接就能下", share.CodeLen), false)
			s.tip(c, t, "只在同一局域网内打得开；对方只能下载，不能上传", true)
		})
	})

	s.itemsBlock(c, t, "正在分享", "", true)
}

// copyBox 是「一条链接」的待遇：浅底框里放地址，复制按钮贴在右边，点完自己
// 变「已复制」——反馈在手指旁边，而不是跑到窗口最底下去报一句。
func (s *shareWindow) copyBox(c *ui.Context, t *ui.Theme, text, label, done string) {
	copied := s.copiedText == text && time.Since(s.copiedAt) < 1500*time.Millisecond
	if copied {
		// 到点请求一帧，把按钮文字换回去。
		c.After(1500*time.Millisecond - time.Since(s.copiedAt))
	}
	label2 := label
	if copied {
		label2 = done
	}
	ui.Row(c).AlignItems(ui.Center).Radius(8).Background(settingsCard(t)).
		BorderWidth(1).BorderColor(t.Border.Alpha(0.45)).
		Padding(3, 4, 3, 10).Children(func() {
		ui.Text(c, text).FontSize(13).SingleLine().Grow(1)
		if ui.Button(c, label2).Clicked() {
			mygo.Clipboard.WriteText(text)
			s.status = done
			s.markCopied(text)
			s.refresh()
		}
	})
}

// copyLabel 是复制按钮的文字：刚复制过就显示「已复制」，1.5 秒后自己变回来。
// 顺带把那一帧请求上——不然没人来把文字换回去。
func (s *shareWindow) copyLabel(c *ui.Context, text, base, done string) string {
	if s.copiedText != text {
		return base
	}
	left := 1500*time.Millisecond - time.Since(s.copiedAt)
	if left <= 0 {
		return base
	}
	c.After(left)
	return done
}

// markCopied 记住刚才复制的是哪一条：按钮要就地变「已复制」，且只变那一条。
func (s *shareWindow) markCopied(text string) {
	s.copiedText = text
	s.copiedAt = time.Now()
}

// tip 是一条小提示。次要（灰）和主要（正常色）分开：一条是「怎么做」，
// 一条是「做不到什么」，性质不同，不该长成一个样子。
func (s *shareWindow) tip(c *ui.Context, t *ui.Theme, text string, muted bool) {
	color := t.Text
	if muted {
		color = t.TextMuted
	}
	ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "·").FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, text).FontSize(12).TextColor(color).Grow(1)
	})
}

// advancedPanel 是底栏上方那块「高级」：网卡、有效期（局域网），或信令服务（跨网）。
// 这三样都是设一次就不动的东西，平时收着，不跟二维码抢最上面的位置。
func (s *shareWindow) advancedPanel(c *ui.Context, t *ui.Theme) {
	if !s.advOpen {
		return
	}
	ui.Divider(c)
	ui.Column(c).Padding(12, 24, 12, 24).Gap(10).Children(func() {
		if s.mode == shareSend && s.way == wayLAN {
			s.bindRow(c, t)
			s.ttlRow(c, t)
			return
		}
		s.signalPanel(c, t)
	})
}

// footer 是窗口底部那条固定操作栏：左边加东西，中间状态，右边主操作。
// 加东西的入口只出现在发送页；接收页左边空着——存盘位置在点「开始接收」
// 的时候问，这儿不摆第二个入口。
func (s *shareWindow) footer(c *ui.Context, t *ui.Theme) {
	ui.Row(c).Padding(9, 20).Gap(10).AlignItems(ui.Center).Children(func() {
		// 左边不再摆「添加文件 / 添加文件夹」：它们和「发一段文本」一起
		// 挪到「要发的东西」标题下面了，同一件事只有一个地方找。
		//
		// 状态一条线：颜色是结论（绿=在跑、红=出事了），文字是细节。
		dot, dotColor := "●", t.TextMuted
		switch {
		case s.failed():
			dotColor = t.Danger
		case s.running():
			dotColor = t.Accent
		}
		ui.Text(c, dot).FontSize(9).TextColor(dotColor)
		ui.Text(c, s.statusLine()).FontSize(11).TextColor(t.TextMuted).Grow(1).SingleLine()

		if s.advOpen {
			if ui.Button(c, "高级 ▴").Clicked() {
				s.advOpen = false
				s.refresh()
			}
		} else if ui.Button(c, "高级 ▾").Clicked() {
			s.advOpen = true
			s.refresh()
		}

		s.footerAction(c, t)
	})
}

// footerAction 是底栏右边那个主操作。每页任何时候只有一个，位置固定，
// 这样「我现在该点哪里」永远不用找。
func (s *shareWindow) footerAction(c *ui.Context, t *ui.Theme) {
	// 收东西那一页
	if s.mode == shareRecv {
		if sn := s.net.snapshot(); sn.role == "receiver" {
			switch sn.stage {
			case p2pWaiting, p2pLinking, p2pTransfer:
				if ui.Button(c, "取消").Clicked() {
					s.cancelNet("已取消接收")
				}
				return
			case p2pDone, p2pFailed:
				if ui.PrimaryButton(c, "再来一次").Clicked() {
					s.net.reset()
					s.refresh()
				}
				return
			}
		}
		// 短码没填够就不能点：点了也只会报一句"位不够"，不如让它灰着，
		// 输入框那块的「3 / 6」会把差几位说清楚。
		ready := share.Valid(share.NormalizeCode(s.net.joinCode))
		btn := ui.PrimaryButton(c, "开始接收").Disabled(!ready)
		if btn.Clicked() {
			s.startRecvNow()
		}
		return
	}

	// 局域网链接已经在跑
	if s.session != nil {
		if s.session.Breached() {
			if ui.PrimaryButton(c, "重新生成链接").Clicked() {
				s.stop()
				s.start()
				s.refresh()
			}
			return
		}
		if ui.Button(c, "停止分享").Clicked() {
			s.stop()
			s.refresh()
		}
		return
	}

	// 跨网那条路已经在跑 / 刚跑完
	if sn := s.net.snapshot(); sn.role == "sender" {
		switch sn.stage {
		case p2pWaiting, p2pLinking, p2pTransfer:
			if ui.Button(c, "取消").Clicked() {
				s.cancelNet("已取消发送")
			}
			return
		case p2pDone, p2pFailed:
			if ui.PrimaryButton(c, "再来一次").Clicked() {
				s.net.reset()
				s.refresh()
			}
			return
		}
	}

	// 空闲：按当前发送方式起一条
	if s.way == wayP2P {
		if ui.PrimaryButton(c, "生成短码").Clicked() {
			s.startSend()
		}
		return
	}
	if ui.PrimaryButton(c, "生成链接").Clicked() {
		if len(s.pending) == 0 && strings.TrimSpace(s.textDraft) == "" {
			s.status = "还没选要发的东西：点上面的「添加文件」「添加文件夹」或「发一段文本」"
			s.refresh()
			return
		}
		s.start()
		s.refresh()
	}
}

// startRecvNow 是「开始接收」全部的前置检查：码够不够、存哪儿。
//
// 目录每次都问一遍（默认上次那个），因为"文件落到哪"是这次的事，不能靠
// 上次的决定；但也不在页面上常驻一个目录框——那样用户一进这页就得先
// 处理「放哪」，而他此刻只想把码填进去。
func (s *shareWindow) startRecvNow() {
	code := share.NormalizeCode(s.net.joinCode)
	if !share.Valid(code) {
		s.status = fmt.Sprintf("短码是 %d 位，现在填了 %d 位", share.CodeLen, len(code))
		s.refresh()
		return
	}
	// 连点两下别弹出两个目录框。
	if !s.pickingDir.CompareAndSwap(false, true) {
		return
	}
	go s.pickDirThenRecv()
}

// cancelNet 收掉跨网那条路，并把话说明白。
func (s *shareWindow) cancelNet(what string) {
	s.net.stop()
	s.net.reset()
	s.status = what
	s.refresh()
}

// statusLine 是底栏那行状态。用户还没做什么的时候，它得说明「下一步点哪」；
// 做过了就报刚才那件事的结果（细节在正文里，这里只给一句结论）。
func (s *shareWindow) statusLine() string {
	if s.status != "" {
		return s.status
	}
	if sn := s.netStage(); sn.role != "" {
		// 阶段细节在正文里（spinner 那行），这里只留一个短标签，别复述。
		switch sn.stage {
		case p2pWaiting:
			if sn.role == "receiver" && sn.channel == "" {
				return "正在局域网里找"
			}
			return "等待对方"
		case p2pLinking:
			return "正在建连"
		case p2pTransfer:
			return "正在传输"
		case p2pDone:
			return "已结束"
		case p2pFailed:
			return "中断了，原因见上面"
		}
	}
	switch {
	case s.mode == shareRecv:
		if s.net == nil || !share.Valid(share.NormalizeCode(s.net.joinCode)) {
			return "把对方给的 6 位短码填进来，就能开始接收"
		}
		return "就绪，点「开始接收」"
	case s.session != nil:
		return "分享中"
	case s.way == wayP2P:
		return "就绪，点「生成短码」开始配对"
	default:
		return "就绪，点「生成链接」开始分享"
	}
}

// netStage 是跨网那半边的当前截面；没建过状态机就返回空的（role 为空）。
func (s *shareWindow) netStage() netSnap {
	if s.net == nil {
		return netSnap{}
	}
	return s.net.snapshot()
}

// running 说明现在是不是有一件事正在进行（链接生成了，或者直连已经起来）。
func (s *shareWindow) running() bool {
	if s.session != nil {
		return true
	}
	return s.senderActive() || s.receiverActive()
}

func (s *shareWindow) senderActive() bool {
	if s.net == nil {
		return false
	}
	sn := s.net.snapshot()
	if sn.role != "sender" {
		return false
	}
	switch sn.stage {
	case p2pWaiting, p2pLinking, p2pTransfer:
		return true
	}
	return false
}

func (s *shareWindow) receiverActive() bool {
	if s.net == nil {
		return false
	}
	sn := s.net.snapshot()
	if sn.role != "receiver" {
		return false
	}
	switch sn.stage {
	case p2pWaiting, p2pLinking, p2pTransfer:
		return true
	}
	return false
}

// failed 说明刚才那件事是失败结束的：竖红点，别让用户以为还在跑。
func (s *shareWindow) failed() bool {
	if s.session != nil && s.session.Breached() {
		return true
	}
	if s.net != nil && s.net.snapshot().stage == p2pFailed {
		return true
	}
	return false
}

// ensureNet 拿到跨网那一半的状态机（第一次用时建）。
// 两页都要读它（接收页也要），所以统一在这里保证非空。
func (s *shareWindow) ensureNet() *netShare {
	if s.net == nil {
		s.net = &netShare{win: s}
	}
	return s.net
}

// ensureQR 只在地址真的变了的时候重画二维码；按 256 出图再缩到 140，边上不糊。
func (s *shareWindow) ensureQR(url string) {
	if s.qrURL == url {
		return
	}
	png, err := qrcode.Encode(url, qrcode.Medium, 256)
	if err != nil {
		return
	}
	bm, err := ui.DecodeBitmap(png)
	if err != nil {
		return
	}
	s.qr, s.qrURL = bm, url
}

// refresh 请求重绘。测试里直接构造的窗口没有 *mygo.Window，那时什么都没得刷。
func (s *shareWindow) refresh() {
	if s.win != nil {
		s.win.Update(func() {})
	}
}

// formatShareCode 把 6 位短码拆成 3+3 显示，方便口头念给对方；复制时仍用原始无空格串。
func formatShareCode(code string) string {
	r := []rune(code)
	if len(r) == 6 {
		return string(r[:3]) + " " + string(r[3:])
	}
	return code
}

// itemsBlock 是「正在分享 / 正在发送」这一块：标题 + 数量体积 + 条目列表。
// mutable=true 时允许中途继续添加/移除（局域网链接支持）；跨网传输清单是快照，
// 传 false 隐藏修改入口避免误解。
func (s *shareWindow) itemsBlock(c *ui.Context, t *ui.Theme, title, empty string, mutable bool) {
	items := s.list()
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(fsLead).Bold()
			if len(items) > 0 {
				ui.Text(c, fmt.Sprintf("%d 项 · %s", len(items), humanSize(sumSize(items)))).
					FontSize(fsCaption).TextColor(t.TextMuted)
			}
		})
		if mutable {
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, "添加文件").Clicked() {
					go s.pickFiles()
				}
				if ui.Button(c, "添加文件夹").Clicked() {
					go s.pickFolder()
				}
			})
		}
		if len(items) == 0 {
			if empty != "" {
				ui.Text(c, empty).FontSize(fsBody).TextColor(t.TextMuted)
			}
			return
		}
		for _, it := range items {
			s.itemRow(c, t, it, mutable)
		}
	})
}

// itemRow 是一个条目：类型图标、名字、体积，以及可选的移除按钮。
func (s *shareWindow) itemRow(c *ui.Context, t *ui.Theme, it share.Item, mutable bool) {
	path, name, size, dir := it.Path, it.Name, it.Size, it.Dir
	ic := glyphFile
	meta := "文件"
	if dir {
		ic = glyphDir
		meta = "文件夹"
	}
	ui.Row(c).Padding(8, 12).Gap(10).AlignItems(ui.Center).Radius(10).
		Background(settingsCard(t)).Children(func() {
		ui.Icon(c, ic).Size(18, 18).TextColor(t.TextMuted).Shrink(0)
		ui.Column(c).Grow(1).Gap(2).Children(func() {
			ui.Text(c, name).FontSize(fsBody).SingleLine()
			ui.Text(c, meta).FontSize(fsCaption).TextColor(t.TextMuted)
		})
		if !dir || size > 0 {
			ui.Text(c, humanSize(size)).FontSize(fsCaption).TextColor(t.TextMuted).Shrink(0)
		}
		if mutable {
			if ui.Button(c, "移除").Clicked() {
				s.remove(path)
				s.refresh()
			}
		}
	})
}

// ttlRow 是「链接有效期」的下拉：到期自动失效，不要常驻分享。
func (s *shareWindow) ttlRow(c *ui.Context, t *ui.Theme) {
	labels := make([]string, 0, len(ttlChoices))
	for _, ch := range ttlChoices {
		labels = append(labels, ch.Label)
	}
	cur := ttlLabel(s.ttlMinutes())
	sel := cur
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "链接有效期").FontSize(12).TextColor(t.TextMuted).Width(72)
		ui.Select(c, &sel, labels).Width(300)
		ui.Text(c, "到期自动失效").FontSize(11).TextColor(t.TextMuted)
	})
	if sel != cur {
		for _, ch := range ttlChoices {
			if ch.Label == sel {
				s.app.cfg.Share.TTLMinutes = ch.Minutes
				if s.app.cfgPath != "" {
					if err := config.Save(s.app.cfg, s.app.cfgPath); err != nil {
						log.Printf("保存有效期设置: %v", err)
					}
				}
				if s.session != nil {
					s.status = "有效期已改，下次「生成链接」时生效"
				} else {
					s.status = "有效期已设为 " + ch.Label
				}
				s.refresh()
				break
			}
		}
	}
}

// bindRow 是「绑哪块网卡」的下拉。默认全部网卡；机器上有 VMware / MuMu 这类
// 虚拟网卡时，自动挑 IP 可能挑错，这里手动固定成真正联网的那块。
func (s *shareWindow) bindRow(c *ui.Context, t *ui.Theme) {
	if len(s.labels) == 0 {
		s.labels, s.values = bindOptions()
	}
	cur := s.labels[0]
	for i, v := range s.values {
		if v == s.app.cfg.Share.Bind {
			cur = s.labels[i]
		}
	}
	sel := cur
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "绑定网卡").FontSize(12).TextColor(t.TextMuted).Width(72)
		ui.Select(c, &sel, s.labels).Width(300)
		if ui.Button(c, "刷新").Clicked() {
			s.labels, s.values = bindOptions()
			s.refresh()
		}
	})
	if sel != cur {
		for i, l := range s.labels {
			if l == sel {
				s.applyBind(s.values[i])
				break
			}
		}
	}
}

// remainText 把剩余时间写成 12:34 / 45 秒 这种样子。
func remainText(d time.Duration) string {
	if d <= 0 {
		return "0 秒"
	}
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%d 秒", sec)
	}
	return fmt.Sprintf("%d:%02d", sec/60, sec%60)
}

func (s *shareWindow) pickFiles() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:   s.win,
		Title:    "选择要共享的文件",
		Multiple: true,
	})
	if err != nil {
		log.Printf("选择文件: %v", err)
		return
	}
	s.add(pickFiles, paths)
}

func (s *shareWindow) pickFolder() {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:    s.win,
		Title:     "选择要共享的文件夹",
		Directory: true,
	})
	if err != nil {
		log.Printf("选择文件夹: %v", err)
		return
	}
	s.add(pickFolders, paths)
}

// add 把挑中的条目加进候选表。kind 是这次挑的是文件还是文件夹：
// 和当前那批不一样就先清场（三种东西互斥，见 pickNone 那段），
// 清场后明说"原来的 N 项移出去了"，别让它们静悄悄消失。
func (s *shareWindow) add(kind int, paths []string) {
	if len(paths) == 0 {
		return
	}
	items := share.ItemOf(paths...)
	if len(items) == 0 {
		s.status = "没有可分享的文件（路径不存在？）"
		s.refresh()
		return
	}
	if s.session != nil {
		added := s.session.Add(paths...)
		if len(added) == 0 {
			s.status = "没有新增（可能已在列表里）"
		} else {
			s.status = fmt.Sprintf("已添加 %d 项", len(added))
		}
		s.refresh()
		return
	}

	// 换了一种东西：清场，再落新的。
	dropped, droppedText := 0, false
	if s.pick != kind {
		dropped = len(s.pending)
		s.pending = nil
		if s.pick == pickText && strings.TrimSpace(s.textDraft) != "" {
			droppedText = true
			s.textDraft = ""
		}
		s.pick = kind
	}

	added := 0
	for _, it := range items {
		dup := false
		for _, p := range s.pending {
			if p.Path == it.Path {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		s.pending = append(s.pending, it)
		added++
	}
	switch {
	case dropped > 0:
		s.status = fmt.Sprintf("已换成发%s，原来那 %d 项移出去了", pickName(kind), dropped)
	case droppedText:
		s.status = fmt.Sprintf("已换成发%s，那段文本清掉了", pickName(kind))
	case added == 0:
		s.status = "没有新增（可能已在列表里）"
	default:
		if sn := s.netStage(); sn.role == "sender" && sn.stage != p2pIdle {
			s.status = fmt.Sprintf("已添加 %d 项，点「再来一次」后下一轮带上", added)
		} else {
			s.status = fmt.Sprintf("已添加 %d 项，点「%s」开始分享", added, addHint(s.way))
		}
	}
	s.refresh()
}

// remove 从列表里去掉一项（还没开始共享时就是从候选里挑掉）。
func (s *shareWindow) remove(path string) {
	if s.session != nil {
		s.session.Remove(path)
		return
	}
	kept := s.pending[:0]
	for _, it := range s.pending {
		if it.Path != path {
			kept = append(kept, it)
		}
	}
	s.pending = kept
	if len(s.pending) == 0 {
		// 最后一项也移走了：这一屏回到"还没选东西"，别留一个空的文件区。
		s.pick = pickNone
	}
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
