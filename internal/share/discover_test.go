package share

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ask 直接向本机的发现口发一句问候，返回应答和源地址。
// 不走 Discover：那个函数会把本机地址滤掉（自己发的广播自己收），
// 而这里要测的正是"应答口有没有把我的码报出去"。
func ask(t *testing.T, code string) (string, *net.UDPAddr) {
	t.Helper()
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		t.Fatalf("开 UDP: %v", err)
	}
	defer c.Close()
	dst := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: discoverPort}
	if _, err := c.WriteToUDP([]byte(discoverAsk+code), dst); err != nil {
		t.Fatalf("发问候: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(600 * time.Millisecond))
	buf := make([]byte, 256)
	n, addr, err := c.ReadFromUDP(buf)
	if err != nil {
		return "", nil
	}
	return string(buf[:n]), addr
}

// 应答口只报自己的码：报对的时候把 HTTP 端口也带上，输错码一声不吭。
func TestDiscoveryAnswersOwnCodeOnly(t *testing.T) {
	s, err := Start("", 0)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer s.Stop()

	if s.udp == nil {
		t.Skip("发现口没抢到端口（另一个实例开着），跳过")
	}

	reply, _ := ask(t, s.Token())
	if reply == "" {
		t.Fatal("本机的码问过去，没人应答")
	}
	p, ok := parseTell(reply, s.Token())
	if !ok {
		t.Fatalf("应答格式不对：%q", reply)
	}
	if p.Port != s.port {
		t.Fatalf("应答里的 HTTP 端口 = %d，实际 %d", p.Port, s.port)
	}

	// 换个码：必须装没听见（不然局域网里谁都能探出"这台机器在分享"）。
	other := "zzzzzz"
	if other == s.Token() {
		other = "yyyyyy"
	}
	if r, _ := ask(t, other); r != "" {
		t.Fatalf("别人的码不该有应答，实际 %q", r)
	}

	// 输错码不能记账：发现口要是也累加失败次数，局域网里扫几十次就能把共享停掉。
	if s.Breached() {
		t.Fatal("发现口上的错码不该触发熔断")
	}
}

// 跨网发送时也要开一条局域网旁路，两条通道必须共用同一个短码。
// 这条测的就是那个入口：给了码就用这个码，广播问得到，Pull 得走通。
func TestStartWithCodeUsesGivenCode(t *testing.T) {
	const want = "kx7m9q"

	src := t.TempDir()
	file := filepath.Join(src, "via-lan.txt")
	if err := os.WriteFile(file, []byte("同一个码两条通道"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := StartWithCode("", 0, want)
	if err != nil {
		t.Fatalf("StartWithCode: %v", err)
	}
	defer s.Stop()
	s.Add(file)

	if s.Token() != want {
		t.Fatalf("码没被采用：拿到 %q，期望 %q", s.Token(), want)
	}

	// 广播问一声：它必须报的是这个码，并且带上真实的 HTTP 端口。
	if s.udp == nil {
		t.Skip("发现口没抢到端口（另一个实例开着），跳过广播这一段")
	}
	reply, _ := ask(t, want)
	if reply == "" {
		t.Fatal("给了码却没应答")
	}
	if p, ok := parseTell(reply, want); !ok || p.Port != s.port {
		t.Fatalf("应答不对：%q（端口应为 %d）", reply, s.port)
	}

	// 真正的取用：接收方拿着同一个码，从这台机器把文件拉下来。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dst := t.TempDir()
	saved, err := Pull(ctx, Peer{IP: "127.0.0.1", Port: s.port}, want, dst, nil, nil)
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "via-lan.txt"))
	if err != nil || string(got) != "同一个码两条通道" {
		t.Fatalf("文件没落地：%v %q（saved=%v）", err, got, saved)
	}

	// 码不合法就得当场拒绝，不能悄悄换一个新码——那会让跨网那条路的房间名对不上。
	if _, err := StartWithCode("", 0, "abc"); err == nil {
		t.Fatal("不合法短码应当报错")
	}
}

// 回执只在码对的时候记一下：跨网发送方靠它判断"对方已经从局域网取走了"。
// 它也是最容易被误读成"写入通道"的东西，所以要连错码一起测——错码必须进不来。
func TestAckMarksSession(t *testing.T) {
	s, err := Start("", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	if !s.AckedAt().IsZero() {
		t.Fatal("还没人回执，时间就已经有了")
	}

	peer := Peer{IP: "127.0.0.1", Port: s.port}
	if err := Ack(context.Background(), peer, s.Token()); err != nil {
		t.Fatalf("回执没送到：%v", err)
	}
	if s.AckedAt().IsZero() {
		t.Fatal("回执到了却没记下来")
	}

	// 错码：走的是 checkToken，应当 404 并且不记时间。
	other := "qqqqqq"
	if other == s.Token() {
		other = "wwwwww"
	}
	if err := Ack(context.Background(), peer, other); err == nil {
		t.Fatal("错码的回执应当失败")
	}
}

// 短码大小写不敏感：手输按了 Shift 也得能对上。
func TestTokenCaseInsensitive(t *testing.T) {
	s, err := Start("", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	up := strings.ToUpper(s.Token())
	if up == s.Token() {
		t.Skip("码里全是数字，没有可翻的字母")
	}
	if !s.checkToken(up) {
		t.Fatalf("大写形态应当通过：%q vs %q", up, s.Token())
	}
}

// Pull 是"装了 Baozi 的一方用短码收东西"的整条路：清单 → 文件 → 目录（保结构）。
func TestPullFilesAndDir(t *testing.T) {
	src := t.TempDir()
	fileA := filepath.Join(src, "a.txt")
	if err := os.WriteFile(fileA, []byte("hello baozi"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 目录里放两层，专门验证 "子目录里的文件也能拉到、并且路径不错位"。
	dirB := filepath.Join(src, "docs")
	if err := os.MkdirAll(filepath.Join(dirB, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "b.md"), []byte("bbb"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirB, "deep", "c.log"), []byte("ccc!"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Start("", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	s.Add(fileA, dirB)
	s.SetText("一段顺带的文本")

	peer := Peer{IP: "127.0.0.1", Port: s.port}
	dst := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var gotText string
	var last Progress
	saved, err := Pull(ctx, peer, s.Token(), dst, func(p Progress) { last = p }, func(tx string) { gotText = tx })
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if gotText != "一段顺带的文本" {
		t.Fatalf("文本没拿到：%q", gotText)
	}
	if len(saved) != 2 {
		t.Fatalf("应当存下 2 项（1 文件 + 1 目录），实际 %d：%v", len(saved), saved)
	}

	read := func(rel, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil {
			t.Fatalf("读 %s: %v", rel, err)
		}
		if string(b) != want {
			t.Fatalf("%s 内容 = %q，期望 %q", rel, b, want)
		}
	}
	read("a.txt", "hello baozi")
	read(filepath.Join("docs", "b.md"), "bbb")
	read(filepath.Join("docs", "deep", "c.log"), "ccc!")

	// 进度得走完：总共 11 + 3 + 4 字节。
	if last.Total <= 0 || last.Done != last.Total {
		t.Fatalf("进度没走完：%d/%d", last.Done, last.Total)
	}
	// 不该留 .baozipart 半成品。
	var leftovers []string
	_ = filepath.WalkDir(dst, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".baozipart") {
			leftovers = append(leftovers, p)
		}
		return nil
	})
	if len(leftovers) > 0 {
		t.Fatalf("留下了临时文件：%v", leftovers)
	}
}

// 目录内文件的路径必须留在目录里：拼出 ../ 不能读到目录外面去。
func TestPullRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(filepath.Dir(root), "outside-"+filepath.Base(root)+".txt")
	if err := os.WriteFile(outside, []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(outside) })

	dir := filepath.Join(root, "pub")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Start("", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	s.Add(dir)

	base := fmt.Sprintf("http://127.0.0.1:%d/s/%s/f/pub/", s.port, s.Token())
	// %2e%2e%2f 在服务端解码成 ../：路径检查必须在解码之后做，才挡得住。
	for _, bad := range []string{"%2e%2e%2f%2e%2e%2f" + filepath.Base(outside), "..%2f..%2fwindows%2fwin.ini"} {
		resp, err := http.Get(base + bad)
		if err != nil {
			t.Fatalf("GET %s: %v", bad, err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("越界路径 %q 应 404，实际 %d", bad, resp.StatusCode)
		}
	}

	// 目录里正常存在的文件仍然要能拿。
	good, err := http.Get(base + "ok.txt")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(good.Body)
	good.Body.Close()
	if good.StatusCode != 200 || string(body) != "ok" {
		t.Fatalf("正常文件取不到：%d %q", good.StatusCode, body)
	}
}

// 端到端：真的广播一遍，看能不能把自己这台机器问出来。
// （单机自己收自己是允许的，见 Discover 的注释。）
func TestDiscoverFindsLiveSession(t *testing.T) {
	s, err := Start("", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if s.udp == nil {
		t.Skip("发现口没抢到端口，跳过")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	peers, err := Discover(ctx, s.Token(), 1500*time.Millisecond)
	if err != nil {
		t.Skipf("这个环境里广播收不回来（%v），跳过", err)
	}
	for _, p := range peers {
		if p.Port == s.port {
			return
		}
	}
	t.Fatalf("广播回来了，但没有一条指向本机 %d：%v", s.port, peers)
}

// 子网定向广播按掩码算：/24 的 .255、/16 的 x.y.255.255；/31、/32 与 IPv6 不产。
func TestSubnetBroadcast(t *testing.T) {
	cases := []struct {
		cidr string
		want string
	}{
		{"192.168.1.10/24", "192.168.1.255"},
		{"10.0.5.7/16", "10.0.255.255"},
		{"172.16.3.4/12", "172.31.255.255"},
		{"192.168.1.1/32", ""},
		{"192.168.1.0/31", ""},
		{"0.0.0.0/0", ""},
		{"fe80::1/64", ""},
	}
	for _, c := range cases {
		ip, ipnet, err := net.ParseCIDR(c.cidr)
		if err != nil {
			t.Fatalf("ParseCIDR(%s): %v", c.cidr, err)
		}
		ipnet.IP = ip
		got := subnetBroadcast(ipnet)
		if c.want == "" {
			if got != nil {
				t.Fatalf("%s 不该有子网广播，实际 %s", c.cidr, got)
			}
			continue
		}
		if got == nil || got.String() != c.want {
			t.Fatalf("%s 的子网广播 = %v，期望 %s", c.cidr, got, c.want)
		}
	}
}

// 发现目标必须不止 255.255.255.255：每块在用 IPv4 网卡各有一个子网广播。
// 只发受限广播时，系统按默认路由只挑一块网卡发，虚拟网卡/双网卡上的对端收不到。
func TestBroadcastTargetsCoverSubnets(t *testing.T) {
	targets := broadcastTargets()
	if len(targets) == 0 || !targets[0].Equal(net.IPv4bcast) {
		t.Fatalf("第一项必须是 255.255.255.255，实际 %v", targets)
	}
	hasSubnet := false
	for _, ip := range targets[1:] {
		if ip.To4() != nil && !ip.Equal(net.IPv4bcast) {
			hasSubnet = true
			break
		}
	}
	if !hasSubnet && len(targets) < 2 {
		t.Skip("这台机器没有可用的非回环 IPv4 网卡")
	}
	if len(targets) > 32 {
		t.Fatalf("广播目标数量异常：%v", targets)
	}
}
