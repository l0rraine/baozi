package main

import (
	"fmt"
	"log"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"

	"baozi/internal/config"
	"baozi/internal/update"
	"baozi/internal/version"
	"baozi/internal/win"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// settingsWindow 是图形化配置。目标是"点几下就完事"：
// 常用的四项（热键、权重、索引范围、自定义命令）都能在这里改，
// 保存后立即生效，不用手动编辑 config.json。
type settingsWindow struct {
	app *application
	win *mygo.Window
	// glass 是和面板同一套的自绘玻璃（圆角 + 边框 + 磨砂）。设置窗当初走的是
	// mygo 的 Vibrancy，而 Win10 的 DWM accent 对 noRedirect 窗口只返回成功、
	// 什么都不画 —— 那个窗口一直是纯色底。现在换成和面板同一份合成。
	glass *subGlass

	// 编辑中的副本，只有点"保存并应用"才写回配置。
	doubleCtrl  bool
	interval    float64
	combo       string
	fullscreen  bool
	openAtLogin bool
	// 启动时不弹面板：只留托盘和双击 Ctrl。
	hideOnStart bool

	// 外观：三项各自"开关 + 程度"。值都用"人话单位"（DIP / 百分比），
	// 保存时由 main.go 的 applyAppearance 折算给绘制层。
	radiusOn   bool
	radiusVal  float64
	opacityOn  bool
	opacityVal float64
	shadowOn   bool
	shadowVal  float64

	wFreq float64
	wType float64
	wAcc  float64

	typeOrder  string
	maxResults float64
	// thumbnails 决定图片/视频显示内容缩略图还是线框图标。
	thumbnails bool
	// iconScale 是图标的倍数（1 = 100%），也是落盘的那个值。界面给几个台阶。
	iconScale float64
	// iconPx 是"自定义"输入框里的像素数（100% 缩放下 22 就是 100%）：
	// 用户填的是像素，存下去的还是 iconScale 折算出来的倍数。
	iconPx float64
	// iconPreset 是下拉里当前选中的那一项（某个台阶标签，或「自定义」）。
	// 单独记一份，是为了让"选了自定义"这个状态活过每一帧重绘。
	iconPreset string

	roots         string
	excludes      string
	includeHidden bool
	rescanMinutes float64

	// 索引服务的 SCM 状态：查一次要连服务管理器（一次 RPC），别每帧都问。
	// 缓存两秒，对一句说明文字来说绰绰有余。
	svcCheckedAt time.Time
	svcInstalled bool
	svcRunning   bool

	// 文件对话框跟随：总开关 + 每一种目录来源各一个勾选
	followOn    bool
	srcExplorer bool
	srcTotalCmd bool
	srcOpus     bool
	srcXyplorer bool
	srcXplorer2 bool
	srcTessoa   bool
	srcArke     bool

	// 关于页：自动检查更新、发现新版后的提醒与自动安装。
	// 检查结果不在这里存 —— 它属于运行时状态，挂在 application.upd 上。
	autoUpdate bool
	// notifyUpdate / autoInstall 是"有新版本以后怎么办"：弹系统通知，还是直接装。
	// 两者可以同时开：自动安装前仍会弹一条"正在更新"。
	notifyUpdate bool
	autoInstall  bool
	// useProxy / proxyAddr 是"关于"页那个"使用代理 地址"复选框。
	// 地址不落盘：每次打开设置（load）都从环境变量/系统代理现读一次，
	// 所以用户把 Clash 换个端口，下次打开设置就跟上了。
	useProxy  bool
	proxyAddr string

	// 自定义命令：结构化编辑（左列选中哪条，右列就改哪条）。
	cmds     []config.Command
	cmdSel   int
	cmdList  ui.ListState
	cmdAlias string // 编辑器里的"激活词"，逗号分隔
	cmdArgs  string // 编辑器里的"参数"，一行一个
	cmdSync  int    // 编辑器上次从哪一条同步来的，-1 表示要重新同步

	// 左栏导航：navSel 是选中的那一项，navList 是它的列表状态（键盘上下也能选）。
	// navPrev 记上一帧选中的是谁，只有变了才滚；navJump 是"这一帧要滚到哪一段"，
	// -1 表示不动——跳转动画每帧都调会让人没法手动滚走。
	navSel  int
	navList ui.ListState
	navPrev int
	navJump int

	// 右栏滚动与左栏的双向同步：
	// track 由 Scroll 容器的 TrackScroll 驱动，记下滚到哪儿、能滚多远；
	// anchors 记每一段卡片在"滚动内容坐标系"里的位置（每帧用 Bounds 折算）；
	// sectionEls 是各段卡片的外层元素（每帧重建，供量位置用）。
	//
	// 点左栏导航 → 交给框架 ScrollIntoView（ScrollNearest + Smooth）：位移最小、
	// 平滑，而且滚动量由真实排版算出来，点同一项每次都停在同一处。
	// 右栏手动滚 → syncNavToScroll 反过来把左栏选中项跟过去（scroll spy）。
	// navFromSpy 标明这次选中项是"跟着滚动变的"，不能反过来再触发一次跳转。
	navFromSpy bool
	//
	// navTarget / navDeadline 是"点了左栏、右栏正滚过去"这档事：在这场平滑滚动
	// 停稳之前，scroll spy 一帧都不许插手。ScrollIntoView 的平滑滚动走的是框架的
	// wheel 动画，ScrollState.Scrolling() 看不见它（为此框架补了 SmoothScrolling）——
	// 不自己上锁的话，滚动经过的每一段都会被阅读线选中一遍，左栏高亮就像踩着
	// 台阶咯噔咯噔走一趟。navDeadline 是兜底：目标一直露不出头时到点放行。
	// navStill 数右栏连续几帧没动：两次才算真停下（跳转起步会有一两帧空窗）。
	navTarget   int
	navDeadline time.Time
	navStill    int
	// spyY 记上次看到右栏滚到哪儿；spyDirty 记"位置动过、还没按结果判定过"。
	// 只有滚动停下来（Y 两帧不变）才反推一次左栏：滚动途中逐帧改选中项，跨越
	// 好几段时高亮会一段一段跳，滚得越快越难看。
	spyY       float32
	spyDirty   bool
	track      ui.ScrollState
	anchors    map[int]float32
	sectionEls []ui.Element

	message string
}

func newSettingsWindow(a *application) *settingsWindow {
	s := &settingsWindow{app: a}
	// 左栏默认停在第一项，navPrev 跟它一样，免得一打开就滚一下；
	// navJump 用 -1 起，表示"这帧别动"。
	s.navPrev = secHotkey
	s.navJump = -1
	s.navTarget = -1
	s.navList.Selected = &s.navSel
	s.win = mygo.NewWindow(mygo.WindowOptions{
		Title: "Baozi 设置",
		// 必须 Hidden：窗口创建即显示，不带这一项的话 Baozi 一启动就弹一个设置窗口，
		// 它会占着任务栏、抢前台，还会让"点任务栏再双击 Ctrl"唤出的面板拿不到焦点。
		Hidden: true,
		// 和面板一样走"整窗自绘"：标题栏和窗口按钮都不要，形状（圆角）由底图画出来。
		// 留着系统标题栏的话，圆角只能靠 SetWindowRgn ——— 那是 1 位掩码，弧上必然是
		// 阶梯；而客户区透明又会露出标题栏下面那条硬边，两边都对不上。
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true,
		Transparent:       true,
		CornerRadius:      0,
		Width:             920,
		Height:            820,
		MinWidth:          800,
		MinHeight:         560,
		Content:           ui.View(s.view),
	})
	s.glass = a.newSubGlass(s.win, "设置")
	// 投影层是独立窗口，窗口拖动它不会跟 —— 不接这个，拖完原地会留一个带直角的空框。
	installShadowFollower(s.win, s.glass)
	s.win.OnResize(func() {
		if s.glass == nil {
			return
		}
		// 尺寸变了底图必须整张重烘（子窗不走平移快路径）。缩放期间先把投影收起来：
		// 每帧重画一张 layered 位图是缩放卡顿的老来源，停手后再补。
		s.glass.hideShadow()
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
	s.load()
	return s
}

// load 把当前配置拷进编辑区。
func (s *settingsWindow) load() {
	cfg := s.app.cfg
	s.doubleCtrl = cfg.Hotkey.DoubleCtrl
	s.interval = float64(cfg.Hotkey.DoubleCtrlIntervalMs)
	s.combo = cfg.Hotkey.Combo
	s.fullscreen = cfg.Hotkey.DisableInFullscreen
	// 自启状态不存 config.json：真正的开关在系统里（Windows 是 Run 键），
	// 用户可能从任务管理器禁用。状态在 ready() 里问过系统一次并缓存下来了
	// （application.openAtLogin），这里直接读缓存——App.OpenAtLogin 会走
	// mygo 主循环，在 ui.Tester 下没有主循环，调它会永久阻塞。
	s.openAtLogin = s.app.openAtLogin.Load()
	s.hideOnStart = cfg.HideOnStart()

	// 外观：开关和程度都读出来。程度不看开关、直接读存着的值 —— 关掉再打开
	// 得回到用户上次调到的那个数，而不是跳回默认。
	s.radiusOn = cfg.Appearance.Radius.On(true)
	s.radiusVal = float64(cfg.Appearance.Radius.Int(config.DefaultPanelRadius, 0, config.MaxPanelRadius))
	s.opacityOn = cfg.Appearance.Opacity.On(true)
	s.opacityVal = float64(cfg.Appearance.Opacity.Int(config.DefaultGlassTransparency, 0, 100))
	s.shadowOn = cfg.Appearance.Shadow.On(true)
	s.shadowVal = float64(cfg.Appearance.Shadow.Int(config.DefaultShadowPct, 0, 100))

	s.wFreq = cfg.Search.Weights.Frequency
	s.wType = cfg.Search.Weights.Type
	s.wAcc = cfg.Search.Weights.Accuracy
	s.typeOrder = strings.Join(cfg.Search.TypeOrder, ", ")
	s.maxResults = float64(cfg.Search.MaxResults)
	s.thumbnails = cfg.ThumbnailsOn()
	s.iconScale = iconScaleOf(cfg, s.app.scale)
	s.iconPreset = iconPresetLabel(s.iconScale)
	s.iconPx = s.iconBasePx() * s.iconScale

	s.roots = strings.Join(cfg.Index.Roots, "\n")
	s.excludes = strings.Join(cfg.Index.Excludes, "\n")
	s.includeHidden = cfg.Index.IncludeHidden
	s.rescanMinutes = float64(cfg.Index.RescanMinutes)

	s.followOn = cfg.DialogFollowOn()
	s.srcExplorer = cfg.PathSourceEnabled(win.SourceExplorer)
	s.srcTotalCmd = cfg.PathSourceEnabled(win.SourceTotalCmd)
	s.srcOpus = cfg.PathSourceEnabled(win.SourceOpus)
	s.srcXyplorer = cfg.PathSourceEnabled(win.SourceXyplorer)
	s.srcXplorer2 = cfg.PathSourceEnabled(win.SourceXplorer2)
	s.srcTessoa = cfg.PathSourceEnabled(win.SourceTessoa)
	s.srcArke = cfg.PathSourceEnabled(win.SourceArke)
	s.autoUpdate = cfg.UpdateAutoCheck()
	s.notifyUpdate = cfg.UpdateNotify()
	s.autoInstall = cfg.UpdateAutoInstall()
	// 代理：开关来自配置，地址来自"现在系统里实际是什么"。load 在每次 show() 时调，
	// 所以这就是"设置打开时读取"。
	s.useProxy = cfg.UpdatesUseProxy()
	s.proxyAddr = update.ProxyAddress()
	update.SetUseProxy(s.useProxy)

	// 自定义命令：编辑器直接改结构化的清单，不再让用户拼竖线。
	s.cmds = append([]config.Command(nil), cfg.Commands...)
	s.cmdSel = 0
	if len(s.cmds) == 0 {
		s.cmdSel = -1
	}
	s.cmdList.Selected = &s.cmdSel
	s.cmdSync = -1
	s.cmdAlias, s.cmdArgs = "", ""

	s.message = ""
}

func (s *settingsWindow) show() {
	s.load()
	// 顺序很讲究：底图必须在 Show() **之前**烘好，投影层必须在 Show() **之后**才显示。
	// 反了的话，窗口上屏的头一两帧是"没有底图的窗"—— 客户区是空的、四角是直角矩形
	// （弧形画在底图里），用户看到的就是"先闪一个空框，然后才整好"。藏着的窗口
	// ClientRect 一样有效，所以能提前烘。
	if s.glass != nil {
		// 句柄是 Show 时才真正建出来的，第一次调用必然摸空 —— 这里补挂一次。
		installShadowFollower(s.win, s.glass)
		s.glass.show()
		s.glass.refresh(true)
	}
	// 再让视图在**藏着的窗口**上先跑一帧：底图铺下去、内容层布局好。
	// 少了这一下，Show() 之后的头几百毫秒窗口是"通体透明"的 —— 第一帧还没画出来，
	// 用户看到的就是"先闪一个空框，然后才整好"（设置页控件多，首帧布局本身就要
	// 几十毫秒）。Update 是 mygo 的强制重绘入口，主线程里调，等价于手动跑一帧。
	s.win.Update(func() {})
	s.win.Show()
	s.win.Focus()
	if s.glass != nil {
		// 显示之后尺寸/位置若还有出入，这里补一次；然后才让投影上屏。
		s.glass.refresh(true)
		s.glass.refreshShadow()
	}
}

// settingsNavItems 是左栏的设置项，顺序和右栏的段落一一对应。
// 「自定义命令」要一整屏（左清单 + 右表单），所以它是单独一页；其余四项同在一页，
// 点哪一项就把右栏滚到哪一段——不切页，别的段还在原地，想接着往下看不用点回来。
var settingsNavItems = []string{"唤出", "界面外观", "文件对话框跟随", "排序", "索引", "自定义命令", "关于"}

const (
	secHotkey = iota
	secAppearance
	secFollow
	secRank
	secIndex
	secCommands
	secAbout
)

// 面板和设置窗共用的字号台阶：11 / 13 / 15 / 16。
//
// 之前是 10/11/12/13/14/15 六档挤在五个像素里。一档只差 1px 算不上层次 ——
// 眼睛分辨不出来，只会觉得"字号好像有点乱"。四档各有明确的职务：
// 11 是说明、路径、读数（比正文淡一档），13 是正文和控件标签，15 是卡片标题，
// 16 是窗口标题。再要新字号先回来看看能不能并进这四档，别又添第五个。
//
// "最矮 11" 也是硬规矩：10px 的中文在 100% 缩放下就是一堆笔画，读不动。
const (
	fsCaption float32 = 11
	fsBody    float32 = 13
	fsLead    float32 = 15
	fsWindow  float32 = 16
)

// 设置页的三级间距：卡片之间 20、卡片里的块之间 12、同一块里的行 8。
//
// 组内必须小于组间。上一版是卡片间距 12、段内 10~14 —— 段与段粘成一片，
// 段内反而在呼吸，卡片的分组等于没做。
const (
	gapSection float32 = 20
	gapBlock   float32 = 12
	gapRow     float32 = 8
)

func (s *settingsWindow) view(c *ui.Context) {
	// 和面板同一套判断：玻璃的明暗跟壁纸走，不跟系统的明暗外观走。
	if s.app != nil && s.app.frost != nil {
		th := ui.LightTheme()
		if s.app.deskDark {
			th = ui.DarkTheme()
		}
		// 圆角裁掉的四角要露出这块窗口自己的底（noRedirect 窗口透不出桌面），
		// 所以清屏色必须是真透明，形状整个交给底图。
		th.Background = ui.Transparent
		c.SetTheme(th)
	}
	t := c.Theme()
	// 和面板同一套字体，切窗口时不换字形。
	usePanelFont(t)
	c.Root().Background(ui.Transparent)
	// 兜底：万一这一帧还没有底图（窗口不是经由 show() 显示的，比如系统恢复、
	// 或者测试里直接 ShowWindow），补烘一次。有了就什么都不做。
	// 投影层同理 —— 没有它，底图弧外那块桌面色就会裸露成"方角"。
	if s.glass != nil {
		if s.glass.bitmap() == nil {
			s.glass.refresh(true)
		}
		if !s.glass.shadowShown() {
			s.glass.refreshShadow()
		}
	}

	// 测试里是直接 &settingsWindow{app: a} 构造的，未必走过 newSettingsWindow，
	// 这里补一次，保证左栏能选、选中项就是 navSel。
	if s.navList.Selected == nil {
		s.navList.Selected = &s.navSel
	}
	// 左栏换了项：是用户点的/键盘选的才发跳转；跟着右栏滚动变的（navFromSpy）
	// 只更新高亮，绝不能再反过来滚一次 —— 否则手一滚就被拽回去。
	if s.navSel != s.navPrev {
		if !s.navFromSpy {
			s.navJump = s.navSel
			// 上锁：右栏滚到目标卡片露头之前，scroll spy 一律闭嘴。
			s.navTarget = s.navSel
			s.navStill = 0
			s.navDeadline = time.Now().Add(settingsNavLock)
		}
		s.navFromSpy = false
		s.navPrev = s.navSel
	}

	ui.Column(c).Fill().Children(func() {
		// 最底层：整窗自绘的玻璃底图（圆角、边框、逐像素 alpha 全在里面）。
		if s.glass != nil {
			s.glass.drawBitmap(c)
		}
		pw, ph := float32(920), float32(820)
		if s.glass != nil {
			pw, ph = s.glass.dipSize()
		}
		// 内容必须放进 Overlay：Absolute 的底图是**后绘制**的（z 序由添加顺序定），
		// 直接平铺在同一层里会把下面所有内容盖住 —— 上一版就是这样：底图铺满、
		// 文字按钮全被压在底下，于是"页面是空的、点不动、也拖不动"。
		ui.Overlay(c, func() {
			ui.Column(c).Absolute().Left(0).Top(0).Size(pw, ph).
				Radius(float32(glassClipRadius)).Clip().
				// 画布：整窗铺一层近实的底色（浅色模式浅灰、深色模式深灰）。
				// 玻璃底图只在四周弧边透出一线，中间这块画布让内容区成为一整片
				// 底色，上面的白色卡片才有对比 —— Argus 那套"卡片浮在画布上"
				// 的层次全靠它。
				Background(settingsCanvas(t)).
				Children(func() {
					s.body(c, t)
				})
		})
	})
}

// body 是窗口的全部内容（顶栏 + 两栏 + 底栏）。单独拿出来是给 Overlay 里那层
// "铺满客户区、裁圆角"的容器当 child 用。
func (s *settingsWindow) body(c *ui.Context, t *ui.Theme) {
	// 顶栏（整条都能拖动窗口：这一版没有系统标题栏，没有它就拿不走窗口）
	// 不带 DragWindow()：那会让 mygo/系统去拖窗口，DWM 直接搬运自绘 alpha 的
	// 表面 —— 四角立刻变直、玻璃也丢。拖动由 subdrag.go 自己接管（顶栏空白区）。
	//
	// Argus 式顶栏：标题一行加粗，说明淡一号另起一行；关闭钮收小、
	// 去掉符号，只留两个字 —— 顶栏是导航区，不是内容区。
	ui.Row(c).Padding(16, 20, 12, 20).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).Gap(3).Children(func() {
			ui.Text(c, "Baozi 设置").FontSize(fsWindow).Bold()
			// 顶栏只留一句"改完就生效"。配置文件路径原先挂在这行后面 ——
			// 一条 60 多字符的绝对路径塞在副标题里，等于每帧都在教用户看路径，
			// 而想找配置的人会去「关于」那一页。
			ui.Text(c, "改动保存后立即生效").FontSize(fsCaption).TextColor(t.TextMuted).SingleLine()
		})
		// 隐藏了窗口按钮，得自己给一个关到托盘的口子。
		if ui.Button(c, "关闭").Clicked() {
			s.win.Hide()
			if s.glass != nil {
				s.glass.hide()
			}
		}
	})

	// 左右两栏：左边是设置项，右边是实际内容。栏与栏之间不再画 1px 分隔线 ——
	// 画布底色加左右两块的留白已经把分区说清楚了，多一条线只会更"旧"。
	// 底边留 12：右栏滚动到底时，最后一张卡片不会贴着底栏。
	ui.Row(c).Grow(1).Padding(0, 20, 12, 20).Gap(16).Children(func() {
		s.navColumn(c, t)
		ui.Column(c).Grow(1).FillHeight().Children(func() {
			if s.navSel == secCommands {
				s.commandsPage(c, t)
			} else {
				s.sectionsColumn(c, t)
			}
		})
	})

	// 底栏和正文之间一条浅线：顶栏没有线、底栏有线，动作区（保存）和
	// 内容区的边界就出来了，又不至于把整窗切成三截。
	ui.Divider(c)
	ui.Row(c).Padding(12, 20, 14, 20).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, s.message).FontSize(fsCaption).TextColor(t.TextMuted).Grow(1).SingleLine()
		if ui.Button(c, "重新载入").Clicked() {
			s.load()
		}
		if ui.PrimaryButton(c, "保存并应用").Clicked() {
			s.save()
		}
	})
}

// navColumn 是左栏：一整块白色圆角卡片，里面是一列设置项。
// 选中项由 List 自己画成 Accent 底（和主面板结果列表同一套），不再另加竖条 ——
// 卡片本身已经把它和画布区分开了。
func (s *settingsWindow) navColumn(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Width(196).FillHeight().Padding(12, 0).Children(func() {
		ui.Column(c).Grow(1).Background(settingsCard(t)).Radius(10).Clip().Children(func() {
			ui.Column(c).Grow(1).Padding(10, 8).Gap(4).Children(func() {
				s.navList.Key = func(i int) any { return settingsNavItems[i] }
				s.navList.Label = func(i int) string { return settingsNavItems[i] }
				ui.List(c, &s.navList, len(settingsNavItems), func(i int) {
					ui.Text(c, settingsNavItems[i]).FontSize(fsBody).Padding(8, 10).Radius(6).SingleLine()
				}).Grow(1)
			})
		})
	})
}

// sectionsColumn 是右栏正文：一段一张白色圆角卡片，卡片之间留 gapSection 的缝 ——
// 不再用分隔线，分组的活儿全交给留白（Argus 的做法）。
//
// 滚动容器挂 TrackScroll，位置记在 s.track 里。两个方向各管一头：
// 点左栏 → section() 里交给框架 ScrollIntoView（位移最小 + 平滑）；
// 手动滚 → 这里每帧量一遍卡片位置，再把左栏选中项跟过去。
func (s *settingsWindow) sectionsColumn(c *ui.Context, t *ui.Theme) {
	s.sectionEls = s.sectionEls[:0]
	// 这一帧有没有跳转请求，要在建卡片之前记下来：section() 建到目标段时
	// 会把它用掉并把 navJump 清成 -1。
	jumped := s.navJump >= 0
	scroll := ui.Scroll(c).TrackScroll(&s.track).Grow(1)
	scroll.Children(func() {
		ui.Column(c).Padding(12, 0, 16, 0).Gap(gapSection).Children(func() {
			s.section(c, t, secHotkey, func() { s.hotkeySection(c, t) })
			s.section(c, t, secAppearance, func() { s.appearanceSection(c, t) })
			s.section(c, t, secFollow, func() { s.followSection(c, t) })
			s.section(c, t, secRank, func() { s.rankSection(c, t) })
			s.section(c, t, secIndex, func() { s.indexSection(c, t) })
			s.section(c, t, secAbout, func() { s.aboutSection(c, t) })
		})
	})
	s.measureAnchors(scroll)
	if jumped {
		// 跳转刚交给框架（它下一帧才动），这一帧别做反向同步，
		// 否则会把用户刚点的项按当前位置改回去。
		return
	}
	s.syncNavToScroll(scroll)
}

// measureAnchors 记下每一段卡片在"滚动内容坐标系"里的位置。
//
// Bounds 给的是视口坐标，会随滚动一起变；减掉视口顶、再加上当前滚动量，
// 折算出来的数就只跟排版有关，滚多少都不变 —— 拿它算跳转和判断"现在看到
// 哪一段"才不会一会儿一个位置。
func (s *settingsWindow) measureAnchors(scroll ui.Element) {
	if s.anchors == nil {
		s.anchors = make(map[int]float32, len(settingsNavItems))
	}
	top := scroll.Bounds().Y
	for idx, el := range s.sectionEls {
		// Bounds 对没有 state 的元素返回空 Rect，H 为 0，自然跳过。
		if b := el.Bounds(); b.H > 0 {
			s.anchors[idx] = b.Y - top + s.track.Y
		}
	}
}

// settingsNavLock 是"点了左栏"这场跳转的兜底期限：目标卡片一直不肯露面
// （布局异常、内容还没量出来）时到点就放行，别让 scroll spy 永久失灵。
const settingsNavLock = 700 * time.Millisecond

// syncNavToScroll 让左栏跟着右栏走：右栏滚到哪一段，左栏就选哪一项。
//
// 判定用一条"阅读线"—— 视口顶往下 navSpyLine 处落在哪张卡片里，就算哪一段；
// 滚到底时最后一段必然在眼前，直接选它（否则内容不够长的那一项永远选不上）。
//
// 三处克制：
//  1. 点了左栏、右栏正在滚过去的这段时间（navTarget >= 0），spy 一律不插手。
//     ScrollIntoView 的平滑滚动走的是框架的 wheel 动画，track.Scrolling() 看不见它，
//     所以自己上锁 —— 否则阅读线会依次碾过中间每一段，高亮就"咯噔咯噔"走一遍。
//  2. 滚动途中不判定，只记位置（spyDirty）：等它停下再按最终位置反推一次。
//  3. 位置没变且没动过，什么都不做 —— "点了导航但内容不用滚"时左栏不能被改回去。
func (s *settingsWindow) syncNavToScroll(scroll ui.Element) {
	if s.navTarget >= 0 {
		// 点了左栏：锁到这场平滑滚动真的走完为止。
		if s.track.SmoothScrolling() {
			s.spyY, s.navStill = s.track.Y, 0
			return
		}
		if s.track.Y != s.spyY {
			s.spyY, s.navStill = s.track.Y, 0
			return
		}
		// 两帧不动才算停：ScrollIntoView 是帧末才把滚动交给框架的，
		// 起步前会有一两帧 Y 没变，这时候别急着解锁。
		if s.navStill++; s.navStill < 2 {
			return
		}
		if s.targetVisible(scroll) || !time.Now().Before(s.navDeadline) {
			// 停下了，目标也在视口里：解锁。这一帧不反推 ——
			// ScrollNearest 是贴边对齐，阅读线往往还压在上一段上。
			s.navTarget = -1
			s.spyDirty = false
		}
		return
	}
	if s.track.Y != s.spyY {
		// 还在滚（滚轮、拖滚动条、惯性都算）：先不动高亮，等它停。
		s.spyY, s.spyDirty = s.track.Y, true
		return
	}
	if !s.spyDirty {
		return
	}
	s.spyDirty = false
	const navSpyLine = 72
	line := s.track.Y + navSpyLine
	best := -1
	for idx := 0; idx <= secAbout; idx++ {
		c, ok := s.anchors[idx]
		if !ok {
			continue
		}
		if c <= line {
			best = idx
		}
	}
	if s.track.MaxY > 0 && s.track.Y >= s.track.MaxY-1 {
		best = secAbout
	}
	if best < 0 || best == s.navSel {
		return
	}
	s.navSel = best
	s.navFromSpy = true
	// 左栏这一帧已经画过了，排一帧让高亮跟上。
	if s.win != nil {
		s.win.Update(func() {})
	}
}

// targetVisible 报告用户点的那一段卡片是否已经和右栏视口相交 —— 也就是
// ScrollIntoView 这场平滑滚动到位了没有。
func (s *settingsWindow) targetVisible(scroll ui.Element) bool {
	if s.navTarget < 0 || s.navTarget >= len(s.sectionEls) {
		return false
	}
	b, v := s.sectionEls[s.navTarget].Bounds(), scroll.Bounds()
	if b.H <= 0 || v.H <= 0 {
		return false
	}
	return b.Y < v.Y+v.H && b.Y+b.H > v.Y
}

// section 把一段设置装进一张白色圆角卡片（标题 + 说明 + 内容），并把卡片
// 外层元素收进 s.sectionEls，供每帧量位置用。
//
// 左栏这一帧点中了这一段，就把它交给 ScrollIntoView：ScrollNearest 表示
// "滚动量最小、刚好露出来"，配 Smooth 就是平滑跟过去 —— 滚动量由框架按
// 真实排版算，同一项点多少次都停在同一处。
func (s *settingsWindow) section(c *ui.Context, t *ui.Theme, idx int, build func()) {
	el := ui.Column(c).Background(ui.Transparent).Children(func() {
		ui.Column(c).Background(settingsCard(t)).Radius(10).
			Padding(18, 20).Gap(gapBlock).Children(build)
	})
	for len(s.sectionEls) <= idx {
		s.sectionEls = append(s.sectionEls, ui.Element{})
	}
	s.sectionEls[idx] = el
	if s.navJump == idx {
		s.navJump = -1
		el.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollNearest, Animation: &ui.Smooth})
	}
}

func (s *settingsWindow) hotkeySection(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Gap(gapBlock).Children(func() {
		sectionTitle(c, t, "唤出", "")
		// 唤出方式（怎么按）和启动行为（开不开机、弹不弹）是两件事，分开成两块：
		// 行距 8、块距 12，一眼能看出"这三行说的是一回事"。
		ui.Column(c).Gap(gapRow).Children(func() {
			ui.Checkbox(c, &s.doubleCtrl, "双击 Ctrl 唤出面板")
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "两次 Ctrl 的最大间隔（毫秒）").FontSize(fsBody).TextColor(t.TextMuted)
				// 下限 100：50ms 那档实测只有"真正的连击"能命中，手速正常的人大半
				// 次数打不开面板，留着只会让人以为坏了。
				// 框里的数就是当前值，右边不再重复一个"200 ms"——同一句话摆两遍只是噪音。
				ui.NumberInput(c, &s.interval, 100, 900, 50).Width(132)
			})
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "备用组合键").FontSize(fsBody).TextColor(t.TextMuted)
				ui.TextInput(c, &s.combo).Width(240).Placeholder("Alt+Shift+Space，留空则不注册")
			})
		})
		ui.Column(c).Gap(gapRow).Children(func() {
			ui.Checkbox(c, &s.fullscreen, "全屏应用（游戏、全屏视频）前台时不响应")
			ui.Checkbox(c, &s.openAtLogin, "开机自动启动")
			// 「静默启动」四个字说不清是哪一步静默：它管的是"开机起来时别弹面板"，
			// 跟上面那条"开机自动启动"是一对，写清楚才看得出先后关系。
			ui.Checkbox(c, &s.hideOnStart, "启动时不弹出面板（只用双击 Ctrl 唤出）")
		})
	})
}

// followSection 是"文件对话框跟随"的开关：一个总开关 + 每一种目录来源各一个勾选。
// 关掉的来源连读都不读（跟随器每次轮询都会问一遍，改完保存立刻生效，不用重启）。
func (s *settingsWindow) followSection(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Gap(gapBlock).Children(func() {
		sectionTitle(c, t, "文件对话框跟随", "")
		ui.Checkbox(c, &s.followOn, "启用跟随")

		// 七个来源排成三列网格。原来是两行 3+4 硬摆：标签「目录来源」占掉 70，
		// 第二行再拿一个等宽空文本占位对齐 —— 右边缘参差，看着像没排完，
		// 而且换一个更长的来源名（Total Commander）就又歪一次。
		// 网格每列等宽、左边缘对齐，多出来的那一项落在最后一行第一格，一眼数得清。
		ui.Column(c).Gap(gapRow).Children(func() {
			ui.Text(c, "目录来源").FontSize(fsBody).TextColor(t.TextMuted)
			// JustifyItems(Start)：勾选框保持自己的宽度，别被拉满整格 ——
			// 拉满之后悬停高亮会铺一大片，七个勾看着像七块色板。
			ui.Grid(c).Columns(3).GapX(16).GapY(gapRow).JustifyItems(ui.Start).Children(func() {
				ui.Checkbox(c, &s.srcExplorer, "资源管理器")
				ui.Checkbox(c, &s.srcTotalCmd, "Total Commander")
				ui.Checkbox(c, &s.srcOpus, "Directory Opus")
				ui.Checkbox(c, &s.srcXyplorer, "XYplorer")
				ui.Checkbox(c, &s.srcXplorer2, "xplorer2")
				ui.Checkbox(c, &s.srcTessoa, "tessoa")
				ui.Checkbox(c, &s.srcArke, "Arke")
			})
		})
	})
}

func (s *settingsWindow) rankSection(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Gap(gapBlock).Children(func() {
		sectionTitle(c, t, "排序", "")
		ui.Column(c).Gap(gapRow).Children(func() {
			sliderRow(c, t, "频次（用得多的靠前）", &s.wFreq)
			sliderRow(c, t, "类型（可执行文件、快捷方式靠前）", &s.wType)
			sliderRow(c, t, "准确性（名字匹配得越准越靠前）", &s.wAcc)
			// 类型优先级是一张十一项的清单。单行输入框只露得出前半截，后半截得在框里
			// 横向拖着看 —— 等于让人记住一张看不见的表。两行多行框一次看全，
			// 逗号和换行都算分隔（splitList 两种都拆）。
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, "类型优先级（越靠前越优先）").FontSize(fsBody).TextColor(t.TextMuted)
				// MinHeight 必须显式压下来：框架给 TextArea 的默认最小高是 Space(20)=80，
				// 不覆盖的话 Height(52) 会被它顶回去，一行字下面留一大片空白。
				ui.TextArea(c, &s.typeOrder).Height(52).MinHeight(52).FontSize(fsBody).
					Placeholder(".exe, .lnk, .msc（逗号或换行分隔）")
			})
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "最多显示结果数").FontSize(fsBody).TextColor(t.TextMuted).Width(150)
				ui.NumberInput(c, &s.maxResults, 10, 500, 10).Width(132)
			})
			ui.Checkbox(c, &s.thumbnails, "图片、视频、PDF 显示内容缩略图")
		})
	})
}

// 面板尺寸没有设置项：直接拖面板的四条边就改，松手后落盘，下次启动照旧。

func (s *settingsWindow) indexSection(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Gap(gapBlock).Children(func() {
		sectionTitle(c, t, "索引", "")
		ui.Column(c).Gap(gapRow).Children(func() {
			ui.Row(c).Gap(12).Children(func() {
				labelledTextArea(c, t, "索引的磁盘/目录", &s.roots)
				labelledTextArea(c, t, "排除的目录名或路径片段", &s.excludes)
			})
			// 自用目录（配置/日志/索引文件）是"收录但不跟增量"：搜得到，但文件时间要等
			// 下次全量重建才刷新。这一行免得用户以为索引坏了。
			// 原来那句把 %LOCALAPPDATA% 整条路径和"属正常现象"都写进去了 ——
			// 用户要的是"我的文件会不会搜不到"，不是变量名，也不是免责声明。
			ui.Text(c, "Baozi 自己的配置、日志和索引文件也会被搜到，但文件时间要等下次全量重建才刷新。").
				FontSize(fsCaption).TextColor(t.TextMuted)
			ui.Checkbox(c, &s.includeHidden, "包含隐藏文件")
			// 索引是实时的（USN 增量 / 目录扫描 + 增量合并），不需要"每隔多久自动
			// 重建一次"这种东西 —— 那只是在给"索引不可信该怎么兜底"找一个数字，
			// 而那个数字谁也说不出该填多少。要重建就按这个按钮，一次算一次。
			// 按钮放在 Row 里：Column 会把子元素横向拉满，一个"立即重建索引"
			// 就变成横贯整张卡的一条 —— 按钮的宽度要跟着字走。
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, "立即重建索引").Clicked() {
					go s.app.rescan()
					if s.app.serviceAlive() {
						s.message = "已请求索引服务重建"
					} else {
						s.message = "已开始后台重建索引"
					}
				}
			})
		})
		// 索引服务：直接读 NTFS 的 USN Journal，比目录扫描快一个量级，代价是要装一个服务。
		ui.Divider(c)
		ui.Column(c).Gap(gapRow).Children(func() {
			installed, running := s.indexServiceState()
			state := indexServiceStateText(s.app.serviceAlive(), running, installed)
			ui.Text(c, "快速索引服务："+state).FontSize(fsBody).TextColor(t.TextMuted)
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, "启用快速索引（需管理员）").Clicked() {
					if err := s.app.runIndexService("--install"); err != nil {
						s.message = "启用失败：" + err.Error()
					} else {
						s.message = "请在 UAC 弹窗里确认，服务装好后索引会自动重建"
					}
				}
				if ui.Button(c, "停用并卸载").Clicked() {
					if err := s.app.runIndexService("--uninstall"); err != nil {
						s.message = "卸载失败：" + err.Error()
					} else {
						s.message = "请在 UAC 弹窗里确认；之后回到目录扫描"
					}
				}
			})
		})
	})
}

// indexServiceState 带缓存地问 SCM：这段只是页面上一句说明，不值得每帧一次 RPC。
func (s *settingsWindow) indexServiceState() (installed, running bool) {
	if time.Since(s.svcCheckedAt) < 2*time.Second {
		return s.svcInstalled, s.svcRunning
	}
	s.svcInstalled, s.svcRunning = indexServiceInfo()
	s.svcCheckedAt = time.Now()
	return s.svcInstalled, s.svcRunning
}

// indexServiceStateText 把「心跳新不新 / 服务进程在不在」翻成一句人话。
//
// 三个状态是递进的，别合并：装上但没启动＝配置问题（勾了选项却没生效）；
// 启动了但没心跳＝它正在建首轮索引（2M 个文件十几秒到几十秒），过一会儿自己会好。
// 把后一种也说成"已安装但未运行"，用户就只能怀疑自己装错了。
func indexServiceStateText(alive, running, installed bool) string {
	switch {
	case alive:
		return "运行中（USN 增量维护，主程序无需管理员权限）"
	case running:
		return "已启动，正在建首轮索引（本轮建完自动转「运行中」）"
	case installed:
		return "已安装但未运行"
	default:
		return "未安装（用目录扫描，普通权限即可）"
	}
}

// aboutSection 是「关于」页：版本、GitHub 地址、更新状态。
//
// 这里**不下载、不替换文件**，只把"有新版本"这件事说清楚并给出下载页：
// 更新一旦会动用户的安装目录，就得有人点一下。检查本身跑在后台，
// 页面上的状态只是读一份快照（application.upd.snapshot），所以打开设置、
// 滚动、点按钮都不会被网络挡住。
func (s *settingsWindow) aboutSection(c *ui.Context, t *ui.Theme) {
	snap := s.app.upd.snapshot()
	ui.Column(c).Gap(gapBlock).Children(func() {
		// 这一页只摆内容，不摆灰色说明：标签、注释、括号里的补充全部去掉，
		// 剩下"版本号 / GitHub 入口 / 更新状态 / 网络 / 开关"五行。
		sectionTitle(c, t, "关于", "")

		// 版本和仓库入口是一块"这是什么"，用 fsLead 收成一整块，不再两行等宽空行。
		ui.Column(c).Gap(gapRow).Children(func() {
			ui.Text(c, version.Display()).FontSize(fsLead).Bold()
			// 按钮包在 Row 里，别被 Column 拉成整行宽。
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, "github.com/"+update.Repo).Clicked() {
					openExternal(update.RepoPage)
				}
			})
		})

		ui.Divider(c)
		ui.Column(c).Gap(gapRow).Children(func() {
			ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Text(c, updateStatusText(snap)).FontSize(fsBody).Grow(1).SingleLine()
				if snap.Newer && !snap.Installing {
					if snap.ZipURL != "" {
						if ui.PrimaryButton(c, "下载并更新").Clicked() {
							s.app.installUpdate(snap)
							s.message = "开始更新 " + snap.Tag + "…"
						}
					}
					if ui.Button(c, "打开下载页").Clicked() {
						page := snap.PageURL
						if page == "" {
							page = update.ReleasePage
						}
						openExternal(page)
					}
				}
				busy := snap.Busy || snap.Installing
				if ui.Button(c, "立即检查").Clicked() {
					if !busy {
						// 不在底栏写"正在检查"：状态行自己已经是"正在检查…"，底栏再挂
						// 一句就变成了两处进度、而且查完没人清它 —— 看着像卡住。
						s.message = ""
						s.app.checkUpdatesNow(func() {
							// 查完排一帧，让这一行文字换成新结果。
							s.win.Update(func() {})
						})
					}
				}
			})
			// 更新日志就摆在按钮下面：用户点"下载并更新"之前，最想知道的是
			// "这一版到底改了什么"。只在真有新版本、且说明里确实有内容时出现
			// —— 已是最新时那块全是上一版的内容；说明只有一句 Full Changelog
			// 时也没东西可看，两种情况都白占一屏。
			if snap.Newer {
				if notes := notesPreview(snap.Notes, 12); notes != "" {
					ui.Column(c).Gap(gapRow).Children(func() {
						ui.Text(c, "更新日志 · "+snap.Tag).FontSize(fsBody).Bold().Grow(1).SingleLine()
						// 日志是这一页的正文，不是脚注：用 13 号读得动。
						// 下方留一档块间距，否则最后一行会贴到"使用代理"那个勾上。
						ui.Text(c, notes).FontSize(fsBody).
							TextColor(t.TextMuted).Padding(0, 0, gapBlock, 0)
					})
				}
			}

			// 代理不写"系统代理/环境变量"这种来源名，只给一个开关和地址：
			// 用户关心的是"走不走 127.0.0.1:7892"，不是这条地址从哪读到的。
			if s.proxyAddr != "" {
				el := ui.Checkbox(c, &s.useProxy, "使用代理 "+s.proxyAddr)
				if el.Changed() {
					// 立刻生效：下一次检查/下载就按新开关走，不必等保存。
					update.SetUseProxy(s.useProxy)
				}
			} else {
				ui.Text(c, "未检测到代理").FontSize(fsBody)
			}
			if res := lastUpdateResult(); res != "" {
				ui.Text(c, res).FontSize(fsBody).SingleLine()
			}
			// 三个开关按"从松到紧"排：查不查 → 要不要吵你 → 要不要自己动手。
			ui.Checkbox(c, &s.autoUpdate, "自动检查新版本")
			ui.Checkbox(c, &s.notifyUpdate, "发现新版本时提醒")
			ui.Checkbox(c, &s.autoInstall, "自动下载并安装")
		})

		// 配置文件路径从顶栏搬到这里：它是"关于这个程序"的信息，不是每帧都要念的
		// 副标题。想找配置的人会翻到这一页，不想找的人不该每次打开设置都读一条
		// 60 多字符的绝对路径。
		ui.Text(c, "配置文件："+s.app.cfgPath).FontSize(fsCaption).
			TextColor(t.TextMuted).SingleLine().Tooltip(s.app.cfgPath)
	})
}

// notesPreview 把 GitHub 的发布说明（markdown 原文）压成一段能在关于页里读的文字。
//
// 不引 markdown 渲染器：这里要的是"扫一眼知道这一版改了什么"，把 # / ** 这些
// 记号去掉、列表换成 ·、链接只留文字就够了。行数也必须收 —— 一次发版的说明
// 可以很长，全铺开会把关于页撑成一米长，反而没人看。
func notesPreview(notes string, maxLines int) string {
	notes = strings.ReplaceAll(notes, "\r\n", "\n")
	notes = mdLink.ReplaceAllString(notes, "$1")

	var out []string
	for _, raw := range strings.Split(notes, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			// 只保留内容之间的空行，开头和结尾的空白不占行数。
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		// 首个标题行丢掉：上面已经有"更新日志 · vX.Y.Z"，再来一句"How's Changed"
		// 就是同一句话说两遍。
		if len(out) == 0 && strings.HasPrefix(line, "#") {
			continue
		}
		// GitHub 自动生成的"Full Changelog: 链接"没有信息量（点进去是一堆 diff）。
		if isFullChangelogLine(line) {
			continue
		}
		line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "__", "")
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			line = "· " + strings.TrimSpace(line[2:])
		}
		out = append(out, line)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if maxLines > 0 && len(out) > maxLines {
		out = append(out[:maxLines], "…")
	}
	return strings.Join(out, "\n")
}

var mdLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// isFullChangelogLine 认出 GitHub 自动生成的那句 "Full Changelog: <链接>"。
//
// 发布说明为空时 GitHub 只给这一句，它对用户没有信息量（点进去是一串 diff），
// 更新日志和通知正文都该跳过它 —— 跳完两块都是空的，界面就自己收起来。
func isFullChangelogLine(line string) bool {
	s := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "*"))
	return strings.HasPrefix(s, "Full Changelog")
}

// updateStatusText 把一份更新快照翻译成一句话。
func updateStatusText(s updateSnapshot) string {
	switch {
	case s.Installing && s.Progress != "":
		// 更新进行中：这一行就是进度条。它比"发现新版本"重要 ——
		// 用户点完按钮最想知道的是"它到底在动没有"。
		return s.Progress
	case s.Busy:
		return "正在检查…"
	case s.Err != "":
		// 错误原样带出来，但截短：API 的报错偶尔很啰嗦，撑不下这一行。
		msg := s.Err
		if r := []rune(msg); len(r) > 90 {
			msg = string(r[:90]) + "…"
		}
		return "检查失败：" + msg
	case s.Progress != "" && !s.Installing:
		// 上一次安装的收尾话（多半是失败原因）。放在"发现新版本"之前：
		// 用户刚点过按钮，最想看到的是"刚才那一下成不成"，而不是"有新版本"。
		return s.Progress
	case s.Newer:
		// 「关于」页不摆括号补充，所以状态行只说结论，版本号都在别处能看到。
		return "发现新版本 " + s.Tag
	case s.Tag != "" && version.IsDev():
		return "开发版 · 线上最新 " + s.Tag
	case s.Tag != "":
		return "已是最新"
	case version.IsDev():
		return "还没查过"
	default:
		return "还没查过"
	}
}

// commandsPage 是「自定义命令」页：左列一排名单，右列编辑选中的那条。
// 左边只负责选，右边才改内容 —— 这样一屏里能同时看到"有哪些命令"和"这条长什么样"。
func (s *settingsWindow) commandsPage(c *ui.Context, t *ui.Theme) {
	s.syncCommandEditor()

	if dup := s.duplicateKeywords(); len(dup) > 0 {
		ui.Row(c).Padding(8, 18).Children(func() {
			ui.Text(c, "激活词重复："+strings.Join(dup, "、")+" —— 这几条会同时出现在结果里，容易点错。").
				FontSize(fsCaption).TextColor(t.Warning)
		})
	}

	// 命令页也是两张卡片：左边清单、右边表单，中间靠留白分开（不画分隔线）。
	ui.Row(c).Grow(1).Padding(12, 0, 16, 0).Gap(16).Children(func() {
		// 左列：清单（一张卡片）
		ui.Column(c).Width(240).FillHeight().Background(settingsCard(t)).Radius(10).Clip().Children(func() {
			ui.Column(c).Grow(1).Padding(14, 12).Gap(gapRow).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "命令").FontSize(fsBody).Bold()
					ui.Text(c, fmt.Sprintf("%d 条", len(s.cmds))).FontSize(fsCaption).TextColor(t.TextMuted)
				})
				ui.Column(c).Grow(1).Children(func() {
					if len(s.cmds) == 0 {
						ui.Text(c, "还没有命令，点下面「新建」").FontSize(fsBody).TextColor(t.TextMuted)
						return
					}
					lst := ui.List(c, &s.cmdList, len(s.cmds), func(i int) {
						ui.Column(c).Padding(6, 10).Radius(6).Gap(2).Children(func() {
							ui.Text(c, s.cmds[i].Name).FontSize(fsBody).SingleLine()
							ui.Text(c, strings.Join(s.cmds[i].Keywords(), " · ")).FontSize(fsCaption).TextColor(t.TextMuted).SingleLine()
						})
					}).Grow(1)
					if lst.Changed() {
						// 换了选中的那条：下一个帧把右列的编辑框搬过去。
						s.cmdSync = -1
					}
				})
				ui.Row(c).Gap(8).Children(func() {
					if ui.Button(c, "新建").Clicked() {
						s.newCommand()
					}
					if ui.Button(c, "删除").Clicked() {
						s.deleteCommand()
					}
				})
			})
		})

		// 右列：表单（一张卡片）
		ui.Column(c).Grow(1).FillHeight().Background(settingsCard(t)).Radius(10).Clip().Children(func() {
			if len(s.cmds) == 0 || s.cmdSel < 0 || s.cmdSel >= len(s.cmds) {
				ui.Column(c).Grow(1).Padding(18).Children(func() {
					ui.Text(c, "左边选一条命令，或者点「新建」加一条。").FontSize(fsBody).TextColor(t.TextMuted)
				})
				return
			}
			cmd := &s.cmds[s.cmdSel]
			ui.Scroll(c).Grow(1).Children(func() {
				ui.Column(c).Padding(18, 20).Gap(gapBlock).Children(func() {
					formField(c, t, "激活词", func() {
						ui.TextInput(c, &s.cmdAlias).Placeholder("关机, shut, shutdown")
					})
					formField(c, t, "显示名", func() {
						ui.TextInput(c, &cmd.Name).Placeholder("定时关机")
					})
					formField(c, t, "程序", func() {
						ui.TextInput(c, &cmd.Exec).Placeholder(`C:\Users\你\脚本.ps1`)
					})
					formField(c, t, "参数", func() {
						ui.TextArea(c, &s.cmdArgs).Height(110).FontSize(fsBody)
					})
					formField(c, t, "工作目录", func() {
						ui.TextInput(c, &cmd.Dir).Placeholder(`D:\1tools  或  {dir}`)
					})

					ui.Checkbox(c, &cmd.KeepOpen, "执行后不收起面板（开终端这类窗口时勾上）")

					// 实时预览这条到底会执行成什么（含脚本自动包的解释器），省得反复试。
					prog, pargs := launchSpec(cmd.Exec, splitLines(s.cmdArgs))
					preview := strings.TrimSpace(prog + " " + strings.Join(pargs, " "))
					ui.Text(c, "将执行："+preview).FontSize(fsCaption).TextColor(t.TextMuted)

					if strings.Contains(s.cmdArgs, "%") && !hasAnyNumberPlaceholder(s.cmdArgs) {
						ui.Text(c, "提示：参数里有 % 但没写 %1…%9 或 %*，那个 % 会被原样传给程序。").FontSize(fsCaption).TextColor(t.Warning)
					}
				})
			})
		})
	})
}

// duplicateKeywords 找出被两条以上命令共用的激活词（只在界面上提示，不拦保存）。
func (s *settingsWindow) duplicateKeywords() []string {
	seen := make(map[string]int, 16)
	var dup []string
	for _, cmd := range s.cmds {
		for _, k := range cmd.Keywords() {
			low := strings.ToLower(k)
			seen[low]++
			if seen[low] == 2 {
				dup = append(dup, k)
			}
		}
	}
	return dup
}

// formField 是右列每一栏：小标题、控件紧贴在下，两栏之间才是 gapBlock。
//
// 以前标题和控件被同一层 Gap(12) 摊平：标题跟"上一个输入框"一样远，跟"自己的
// 输入框"也一样远 —— 眼睛读不出哪一行属于哪个标题。现在标题到控件 6，栏与栏 12。
func formField(c *ui.Context, t *ui.Theme, label string, build func()) {
	ui.Column(c).Gap(6).Children(func() {
		ui.Text(c, label).FontSize(fsBody).Bold()
		build()
	})
}

func hasAnyNumberPlaceholder(s string) bool {
	for i := byte('1'); i <= '9'; i++ {
		if strings.Contains(s, "%"+string(i)) {
			return true
		}
	}
	return false
}

// syncCommandEditor 把选中那条的"文本型"字段搬进编辑框。
// 只在这一条换了的时候搬，否则每帧都会把用户正在敲的字覆盖掉。
func (s *settingsWindow) syncCommandEditor() {
	if len(s.cmds) == 0 {
		s.cmdSel = -1
		s.cmdSync = -1
		s.cmdAlias, s.cmdArgs = "", ""
		return
	}
	if s.cmdSel < 0 || s.cmdSel >= len(s.cmds) {
		s.cmdSel = 0
	}
	if s.cmdSync == s.cmdSel {
		return
	}
	c := s.cmds[s.cmdSel]
	s.cmdAlias = strings.Join(c.Keywords(), ", ")
	s.cmdArgs = strings.Join(c.Args, "\n")
	s.cmdSync = s.cmdSel
}

// commitCommandEditor 把编辑框里的文本写回选中的那条（保存、新建、删除、切条目前都先调）。
//
// 只有编辑框已经和选中的那条同步过（cmdSync == cmdSel）才写回。否则那几行文本
// 根本不是这条命令的内容 —— 典型场景：本次会话压根没打开过「自定义命令」页，
// cmdAlias/cmdArgs 还是空的，这时候点「保存」会把选中那条的激活词和参数清空，
// 而保存前的归一化又会把"没激活词"的条目当空壳丢掉：命令就这么一条条消失了。
func (s *settingsWindow) commitCommandEditor() {
	if len(s.cmds) == 0 || s.cmdSel < 0 || s.cmdSel >= len(s.cmds) {
		return
	}
	if s.cmdSync != s.cmdSel {
		return
	}
	cmd := &s.cmds[s.cmdSel]
	cmd.Args = splitLines(s.cmdArgs)
	kws := splitKeywords(s.cmdAlias)
	if len(kws) == 0 {
		cmd.Keyword, cmd.Aliases = "", nil
		return
	}
	cmd.Keyword, cmd.Aliases = kws[0], kws[1:]
}

func (s *settingsWindow) newCommand() {
	s.commitCommandEditor()
	s.cmds = append(s.cmds, config.Command{Name: "新命令"})
	s.cmdSel = len(s.cmds) - 1
	s.cmdSync = -1
}

func (s *settingsWindow) deleteCommand() {
	if len(s.cmds) == 0 || s.cmdSel < 0 {
		return
	}
	s.cmds = append(s.cmds[:s.cmdSel], s.cmds[s.cmdSel+1:]...)
	if len(s.cmds) == 0 {
		s.cmdSel = -1
	} else if s.cmdSel >= len(s.cmds) {
		s.cmdSel = len(s.cmds) - 1
	}
	s.cmdSync = -1
}

// splitKeywords 拆"激活词"那一栏：逗号、竖线、顿号、空格都算分隔。
func splitKeywords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return r == ',' || r == '，' || r == '|' || r == '、' || unicode.IsSpace(r)
	})
}

func sectionTitle(c *ui.Context, t *ui.Theme, title, desc string) {
	// Argus 式卡片头：标题一行加粗，说明淡一档挂在下面；有说明时标题下加一条
	// 浅分隔线，把"这段叫什么"和"这段有什么"分开。desc 为空就只留标题。
	// 标题 fsLead：和卡片正文（fsBody）拉开一档层次，一眼能认出每段的"名头"。
	ui.Column(c).Gap(6).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(fsLead).Bold()
			// desc 为空就整行不画：界面上只留标题，说明文字一律不摆出来。
			if desc != "" {
				ui.Text(c, desc).FontSize(fsCaption).TextColor(t.TextMuted)
			}
		})
		if desc != "" {
			ui.Divider(c)
		}
	})
}

// settingsCanvas 是设置窗的画布底色：浅色模式一层极浅的灰（比白色卡片深半档），
// 深色模式一层深灰。玻璃底图只负责四周弧边那一线，中间由它铺平 ——
// 白色卡片浮在这层底色上，层次就出来了。
func settingsCanvas(t *ui.Theme) ui.Color {
	if isDarkTheme(t) {
		return ui.Hex("#1c1d21")
	}
	return ui.Hex("#f2f3f5")
}

// settingsCard 是卡片的底色：浅色模式纯白，深色模式比画布亮一档的深灰。
func settingsCard(t *ui.Theme) ui.Color {
	if isDarkTheme(t) {
		return ui.Hex("#26272c")
	}
	return ui.Hex("#ffffff")
}

// isDarkTheme 看主题自带的 Dark 标志（LightTheme 是 false、DarkTheme 是 true）。
// 不能拿 t.Background 的亮度判断：view() 里为了玻璃裁角把它清成了 Transparent
// （全 0），亮度恒为 0，那样深色浅色都会被判成深色。
func isDarkTheme(t *ui.Theme) bool {
	return t.Dark
}

// iconCustomLabel 是下拉里"自定义"那一项：选它才露出像素滑杆。
const iconCustomLabel = "自定义"

// iconScaleSteps 是图标大小的几个台阶。100% 就是系统缩放下的默认大小，
// 所以这几个数不是"绝对尺寸"，而是"在默认基础上再放大缩小多少"。
// 50% 正好压在下限（MinIconScale）：再小图标就认不出来了。
var iconScaleSteps = []struct {
	Label string
	Value float64
}{
	{"50%", 0.5},
	{"75%", 0.75},
	{"100%", 1},
	{"125%", 1.25},
	{"150%", 1.5},
	{"175%", 1.75},
	{"200%", 2},
}

func iconScaleLabels() []string {
	out := make([]string, 0, len(iconScaleSteps)+1)
	for _, s := range iconScaleSteps {
		out = append(out, s.Label)
	}
	return append(out, iconCustomLabel)
}

// iconPresetLabel 报告当前倍数落在哪个台阶上；不在任何一个台阶上就是"自定义"。
func iconPresetLabel(k float64) string {
	for _, s := range iconScaleSteps {
		if math.Abs(s.Value-k) < 0.005 {
			return s.Label
		}
	}
	return iconCustomLabel
}

// iconPresetValue 把台阶标签换回倍数；"自定义"没有对应值。
func iconPresetValue(label string) (float64, bool) {
	for _, s := range iconScaleSteps {
		if s.Label == label {
			return s.Value, true
		}
	}
	return 0, false
}

// iconScaleOf 是"配置里到底该按几倍画"：新字段优先；老配置里存的是像素，
// 按当时的默认大小折成倍数，免得升级后图标突然变了个样。
func iconScaleOf(cfg *config.Config, sysScale float32) float64 {
	if k := cfg.Search.IconScale; k > 0 {
		return config.ClampIconScale(k)
	}
	if n := cfg.Search.IconSize; n > 0 {
		base := float64(config.BaseIconSize)
		if sysScale > 0 {
			base *= float64(sysScale)
		}
		return config.ClampIconScale(float64(n) / base)
	}
	return 1
}

// iconBasePx 是 100%（也就是"系统缩放下的默认大小"）在当前缩放下的像素数：
// 100% 屏 22、125% 屏 27.5。台阶百分比和自定义像素都以它为基准换算。
func (s *settingsWindow) iconBasePx() float64 {
	scale := float64(s.app.scale)
	if scale <= 0 {
		scale = 1
	}
	return float64(config.BaseIconSize) * scale
}

// iconPreview 在"图标大小"旁边说清现在到底会画多大：只给实际像素。
// 不再带箭头、也不再报系统缩放比例 —— 那是环境参数，用户改不了它，
// 摆在设置页里只会让人以为它是个可调的东西。
func (s *settingsWindow) iconPreview() string {
	return fmt.Sprintf("%.1f 像素", s.iconBasePx()*config.ClampIconScale(s.iconScale))
}

func sliderRow(c *ui.Context, t *ui.Theme, label string, value *float64) {
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).FontSize(fsBody).TextColor(t.TextMuted).Width(230)
		ui.Slider(c, value, 0, 1).Grow(1)
		ui.Text(c, fmt.Sprintf("%.2f", *value)).FontSize(fsBody).Width(48)
	})
}

// appearanceSection 是面板外观：圆角、玻璃不透明度、投影，各自"开关 + 程度"。
//
// 只影响主面板，不影响设置窗和文件互传窗：那两个是 mygo 的系统玻璃窗口，
// 形状由系统管；面板是整窗自绘的（见 glass.go / backing.go），因此这三项都能自己调。
func (s *settingsWindow) appearanceSection(c *ui.Context, t *ui.Theme) {
	ui.Column(c).Gap(gapBlock).Children(func() {
		sectionTitle(c, t, "界面外观", "")
		// 三项横向并排：它们互不相干、各自只有一句标签，竖着排会白占两行。
		ui.Row(c).Gap(24).AlignItems(ui.Center).Children(func() {
			toggleRow(c, t, &s.radiusOn, "圆角")
			toggleRow(c, t, &s.opacityOn, "透明度")
			toggleRow(c, t, &s.shadowOn, "投影")
		})
		// 图标大小也归这里：它改的是"面板长什么样"，不是"搜什么、怎么排"。
		s.iconSizeRow(c, t)
	})
}

// iconSizeRow 是"图标大小"这一行：下拉给几个台阶，选「自定义」时用滑杆调像素。
//
// 台阶仍按倍数存（75% = 系统默认大小的 0.75 倍）：默认大小本身随系统缩放变
// （125% 屏上是 27.5），所以百分比才是稳的那个刻度。自定义那一档反过来只用
// 像素 —— 用户盯着面板上的图标，能说出口的只有"28 像素"，不是"1.27 倍"。
// 滑杆两头就是 0.5~3 倍折算出来的像素数，换算在这一行做完，配置里存的还是倍数。
func (s *settingsWindow) iconSizeRow(c *ui.Context, t *ui.Theme) {
	base := s.iconBasePx()
	sel := s.iconPreset
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		// 标签只占 110：这一行还要塞下拉、滑杆和读数，跟「排序」那种 150/230 的
		// 宽标签对齐没意义 —— 挤到边上读数就会被窗口裁掉。
		ui.Text(c, "图标大小").FontSize(fsBody).TextColor(t.TextMuted).Width(110)
		ui.Select(c, &sel, iconScaleLabels()).Width(130)
		// 选台阶直接落到那个倍数；选「自定义」才露出像素输入框。
		// 选择本身记在 s.iconPreset 里 —— 否则手输一个不在台阶上的值之后，
		// 下拉会自己跳回最近的台阶，输入框跟着消失。
		if sel != s.iconPreset {
			s.iconPreset = sel
			if v, ok := iconPresetValue(sel); ok {
				s.iconScale = v
				s.iconPx = base * v
			} else {
				// 进自定义时把当前大小换成像素摆进输入框，别留一个上次的数。
				s.iconPx = base * config.ClampIconScale(s.iconScale)
			}
		}
		if sel == iconCustomLabel {
			// 「自定义」给一条滑杆：左右拖动改像素，右边的数跟着走。
			// 这里原来是个 NumberInput，90 宽塞不下"输入框 + 减 + 加"，数字还会
			// 随焦点在框里飘（用户原话："不伦不类"）—— 一行里要能调又要能看，
			// 滑杆比三个挤在一起的控件清楚得多。
			lo, hi := math.Round(base*config.MinIconScale), math.Round(base*config.MaxIconScale)
			ui.Slider(c, &s.iconPx, lo, hi).Grow(1)
			// 像素是整数：拖动时按整数落，别让 29.999 这种数流进配置和读数。
			s.iconPx = math.Round(s.iconPx)
			s.iconScale = config.ClampIconScale(s.iconPx / base)
			ui.Text(c, fmt.Sprintf("%.0f 像素", s.iconPx)).FontSize(fsBody).Width(72)
		} else {
			ui.Text(c, s.iconPreview()).FontSize(fsCaption).TextColor(t.TextMuted)
		}
	})
}

// toggleRow 是"一个勾选"的一行。外观三项不再让用户填数、也不再挂说明：
// 面板上真能看出来的只有"有/没有"，一个 px 或一个百分比对眼睛没有意义。
// 程度值仍在配置里（沿用上次保存的），只是不在界面上摆出来。
func toggleRow(c *ui.Context, t *ui.Theme, on *bool, label string) {
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Checkbox(c, on, label)
	})
}

// toggleSliderRow 是"一个勾选 + 一条滑杆 + 一个数"的一行：勾选管要不要，
// 滑杆管程度。滑杆和数值在第二行，第一行留给说明文字，读起来不挤。
//
// show 把滑杆里的值换成给用户看的文字（像素、百分比……）—— 配置里存的是 DIP，
// 屏幕上看到的是像素，两者差一个 DPI 缩放，不换算用户根本对不上。
func toggleSliderRow(c *ui.Context, t *ui.Theme, on *bool, val *float64,
	label string, lo, hi float64, hint string, show func(float64) string) {
	if show == nil {
		show = func(v float64) string { return fmt.Sprintf("%.0f", v) }
	}
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Checkbox(c, on, label)
			ui.Text(c, hint).FontSize(fsCaption).TextColor(t.TextMuted)
		})
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Slider(c, val, lo, hi).Grow(1)
			ui.Text(c, show(*val)).FontSize(fsBody).Width(84)
		})
	})
}

func labelledTextArea(c *ui.Context, t *ui.Theme, label string, value *string) {
	ui.Column(c).Grow(1).Gap(6).Children(func() {
		ui.Text(c, label).FontSize(fsBody).TextColor(t.TextMuted)
		ui.TextArea(c, value).Height(110).FontSize(fsBody)
	})
}

// save 解析编辑区、写盘、热更新配置并重启钩子。
func (s *settingsWindow) save() {
	cfg := *s.app.cfg // 浅拷贝：只改本窗口负责的字段，别的字段原样保留
	cfg.Hotkey.DoubleCtrl = s.doubleCtrl
	cfg.Hotkey.DoubleCtrlIntervalMs = int(s.interval)
	cfg.Hotkey.Combo = strings.TrimSpace(s.combo)
	cfg.Hotkey.DisableInFullscreen = s.fullscreen

	cfg.Search.Weights = config.Weights{Frequency: s.wFreq, Type: s.wType, Accuracy: s.wAcc}
	cfg.Search.TypeOrder = splitList(s.typeOrder)
	cfg.Search.MaxResults = int(s.maxResults)
	cfg.Search.Thumbnails = boolPtr(s.thumbnails)
	// 自定义像素只在保存这一刻再折一次：输入框里的数就是最后一眼看到的那个，
	// 中间万一有哪一帧没走到，这里也不会把用户刚填的数丢掉。
	if s.iconPreset == iconCustomLabel {
		s.iconScale = config.ClampIconScale(s.iconPx / s.iconBasePx())
	}
	cfg.Search.IconScale = config.ClampIconScale(s.iconScale)
	// 旧字段清零：两套值同时存在时没人说得清该信哪个。
	cfg.Search.IconSize = 0

	oldRoots := s.app.cfg.Index.Roots
	oldExcludes := s.app.cfg.Index.Excludes
	oldFrozen := s.app.cfg.Index.Frozen
	oldIncludeHidden := s.app.cfg.Index.IncludeHidden
	cfg.Index.Roots = splitLines(s.roots)
	cfg.Index.Excludes = splitLines(s.excludes)
	cfg.Index.IncludeHidden = s.includeHidden
	cfg.Index.RescanMinutes = int(s.rescanMinutes)

	// 自定义命令：先把编辑器里的文本写回，再归一化 —— 激活词去重、
	// 空壳条目（新建后没填程序的）不落盘，免得配置里留一堆跑不起来的命令。
	s.commitCommandEditor()
	cmds := make([]config.Command, 0, len(s.cmds))
	for _, c := range s.cmds {
		kws := config.Command{Keyword: c.Keyword, Aliases: c.Aliases}.Keywords()
		c.Keyword, c.Aliases = "", nil
		if len(kws) > 0 {
			c.Keyword, c.Aliases = kws[0], kws[1:]
		}
		c.Name = strings.TrimSpace(c.Name)
		c.Exec = strings.TrimSpace(c.Exec)
		c.Dir = strings.TrimSpace(c.Dir)
		if c.Exec == "" || len(kws) == 0 {
			continue
		}
		if c.Name == "" {
			c.Name = c.Exec
		}
		cmds = append(cmds, c)
	}
	cfg.Commands = cmds
	s.cmds = append([]config.Command(nil), cmds...)
	if s.cmdSel >= len(s.cmds) {
		s.cmdSel = len(s.cmds) - 1
	}
	s.cmdSync = -1

	// 外观：三项"开关 + 程度"都写具体值（指针全填上）。不写的话读回来会落到
	// "缺省即开 / 用默认值"，用户刚调的数就没了。
	rOn, oOn, shOn := s.radiusOn, s.opacityOn, s.shadowOn
	rVal := int(math.Round(s.radiusVal))
	oVal := int(math.Round(s.opacityVal))
	shVal := int(math.Round(s.shadowVal))
	cfg.Appearance = config.Appearance{
		Radius:  config.Toggle{Enabled: &rOn, Value: &rVal},
		Opacity: config.Toggle{Enabled: &oOn, Value: &oVal},
		Shadow:  config.Toggle{Enabled: &shOn, Value: &shVal},
	}
	hide := s.hideOnStart
	cfg.Startup = config.Startup{HideOnStart: &hide}

	// 文件对话框跟随：总开关 + 各来源。写具体布尔值（不是省略），
	// 这样用户一旦手动关掉某个来源，下次读配置不会被"缺省即开"又打开。
	followOn := s.followOn
	cfg.DialogFollow = &followOn
	cfg.PathSources = &config.PathSources{
		Explorer: boolPtr(s.srcExplorer),
		TotalCmd: boolPtr(s.srcTotalCmd),
		Opus:     boolPtr(s.srcOpus),
		Xyplorer: boolPtr(s.srcXyplorer),
		Xplorer2: boolPtr(s.srcXplorer2),
		Tessoa:   boolPtr(s.srcTessoa),
		Arke:     boolPtr(s.srcArke),
	}
	// 关于页：自动检查更新 + 提醒 / 自动安装 + 用不用代理，都写具体值
	// （前两项缺省是开/关，代理缺省是开）。
	auto := s.autoUpdate
	notify := s.notifyUpdate
	autoInstall := s.autoInstall
	if autoInstall {
		// 自动安装的前提是"会去查"：单独开这一项等于什么都不做，
		// 用户看到的却是"我明明勾了自动更新"。这里顺手把检查也打开。
		auto = true
	}
	proxyOn := s.useProxy
	cfg.Updates = config.Updates{
		AutoCheck:   &auto,
		Notify:      &notify,
		AutoInstall: &autoInstall,
		UseProxy:    &proxyOn,
	}

	if err := config.Save(&cfg, s.app.cfgPath); err != nil {
		s.message = "保存失败：" + err.Error()
		log.Printf("保存配置: %v", err)
		return
	}

	oldCombo := s.app.cfg.Hotkey.Combo
	s.app.cfg = &cfg

	// 外观：先让包级变量跟着配置走（圆角 / 不透明度 / 阴影强度），再把屏幕上
	// 已经画着的东西重建一遍 —— 底图的弧、内容层那条弧、投影层。
	applyAppearance(s.app.cfg)
	s.app.applyAppearanceNow()

	// 自启开关落到系统里（不写 config.json）。失败要把原因说出来，不能假装成功。
	if s.openAtLogin != s.app.openAtLogin.Load() {
		if err := mygo.App.SetOpenAtLogin(s.openAtLogin); err != nil {
			log.Printf("设置开机自启: %v", err)
			s.message = "开机自启设置失败：" + err.Error()
			s.win.Update(func() {})
			return
		}
		s.app.openAtLogin.Store(s.openAtLogin)
		log.Printf("开机自启: %v", s.openAtLogin)
		// 托盘里那个「开机启动」勾选要同步，否则两个入口显示相反的状态。
		if s.app.menu != nil {
			if it := s.app.menu.ItemByID("login"); it != nil {
				it.SetChecked(s.openAtLogin)
			}
		}
	}

	// 组合键要重新注册；钩子进程读的是 config.json，必须重启才能拿到新间隔。
	s.app.restartHotkeys(oldCombo)
	s.app.restartHook()
	// 跟随器的总开关 / 来源勾选：不重启进程，改完立刻按新配置走。
	s.app.syncFollow()

	// 索引规则变了就得重建：排除规则 / 包含隐藏文件都是**扫描时**才看的东西，
	// 光把新值写进配置，索引里那批"已经被排除、但当初扫进来了"的条目照样在，
	// 用户搜得到、却被告知"已保存并生效"。根目录变化一直会重建，排除规则和它
	// 同源同命（一样是后台跑，不挡面板）。
	rootsDirty := rootsChanged(oldRoots, cfg.Index.Roots)
	rulesDirty := oldIncludeHidden != cfg.Index.IncludeHidden ||
		excludesChanged(oldExcludes, cfg.Index.Excludes) ||
		// 冻结规则（收录但不跟增量）也决定"哪些条目进得来"，同属扫描期规则。
		excludesChanged(oldFrozen, cfg.Index.Frozen)
	switch {
	case rootsDirty:
		s.message = "已保存，正在按新的索引范围重建"
		go s.app.rescan()
	case rulesDirty:
		s.message = "已保存，正在按新的排除规则重建索引"
		go s.app.rescan()
	default:
		s.message = "已保存并生效"
	}
	s.app.refilter()
	// 刚在设置里把"自动检查"打开（或本来就开着）：立刻查一次，别让用户
	// 保存完还要再点一下"立即检查"才看到结果。只在从没查过时补这一次，
	// 避免每点一次保存就敲一遍 GitHub。
	if auto && s.app.upd.snapshot().At.IsZero() {
		s.app.checkUpdatesNow(nil)
	}
	// refilter 在"查询为空"那条路上只换了 a.results，没有排帧（它平时跑在
	// 输入事件里，输入本身就会带一帧）。设置页是静着保存的，得自己叫一声，
	// 否则改图标大小 / 最多结果数之后，面板要等下次敲键才变样。
	if s.app.panelUp.Load() {
		s.app.panel.Update(func() {})
	}
	s.win.Update(func() {})
}

// restartHotkeys 重新注册备用组合键。
func (a *application) restartHotkeys(oldCombo string) {
	if oldCombo != "" && oldCombo != a.cfg.Hotkey.Combo {
		mygo.GlobalShortcut.Unregister(oldCombo)
	}
	if a.cfg.Hotkey.Combo == "" {
		return
	}
	if err := mygo.GlobalShortcut.Register(a.cfg.Hotkey.Combo, a.toggle); err != nil {
		log.Printf("注册组合键 %s 失败: %v", a.cfg.Hotkey.Combo, err)
		a.setStatus("组合键被占用：" + a.cfg.Hotkey.Combo)
	}
}

// restartHook 杀掉旧钩子再起一个新的（新进程会重新读配置）。
func (a *application) restartHook() {
	if a.hookIn != nil {
		_ = a.hookIn.Close()
		a.hookIn = nil
	}
	if a.hook != nil && a.hook.Process != nil {
		done := make(chan struct{})
		go func() { _ = a.hook.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = a.hook.Process.Kill()
		}
		a.hook = nil
	}
	a.startHook()
}

// boolPtr 给"写了具体值"的配置项用：设置页保存时，每个来源都写明确的 true/false，
// 这样用户关掉某个来源之后，不会因为"缺省即开"又给它打开。
func boolPtr(v bool) *bool { return &v }

func splitList(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func splitLines(s string) []string {
	out := make([]string, 0, 16)
	for _, line := range strings.Split(s, "\n") {
		if v := strings.TrimSpace(strings.TrimSuffix(line, "\r")); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// parseCommands 解析 "关键字 | 名称 | 程序 | 参数"。
// 界面已经换成结构化编辑，这个解析只留给旧文本格式的兼容/排查用。
func parseCommands(text string) []config.Command {
	out := make([]config.Command, 0, 16)
	for _, line := range splitLines(text) {
		fields := strings.Split(line, "|")
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		if len(fields) == 0 || fields[0] == "" {
			continue
		}
		cmd := config.Command{Keyword: fields[0]}
		switch len(fields) {
		case 1:
			cmd.Exec = fields[0]
			cmd.Name = fields[0]
		case 2:
			cmd.Exec = fields[1]
			cmd.Name = fields[1]
		default:
			cmd.Name = fields[1]
			cmd.Exec = fields[2]
			if len(fields) > 3 {
				cmd.Args = splitList(fields[3])
			}
		}
		if cmd.Name == "" {
			cmd.Name = cmd.Exec
		}
		out = append(out, cmd)
	}
	return out
}
