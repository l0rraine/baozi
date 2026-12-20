package share

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 局域网发现：短码本身不告诉你对面在哪台机器上，得在网里问一声。
//
// 接收端向广播地址发 "BAOZI/1 FIND <码>"，持有这个码的实例回
// "BAOZI/1 HERE <码> <HTTP 端口>"，回包的源地址就是它的 IP。
// 端口固定在下面这个数上：接收端不知道对面开在哪个随机端口，只能约定一个
// 大家都听的号。抢不到（同机开了两个 Baozi）就降级成"只走浏览器链接"。
const (
	discoverPort = 45917
	discoverAsk  = "BAOZI/1 FIND "
	discoverTell = "BAOZI/1 HERE "
)

// startDiscovery 起一个应答口。抢不到端口不是错误：浏览器那条路照样能用，
// 只是别的 Baozi 没法用短码找到本机。
func (s *Session) startDiscovery() {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: discoverPort})
	if err != nil {
		// 不报错退出（浏览器链接照常能用），但留一条日志：同机开了两个实例
		// 或者别的程序占了 UDP 端口时，短码发现会静默失效，排查时得看得见。
		log.Printf("局域网发现口 UDP %d 没起来（短码发现不可用，浏览器链接不受影响）: %v", discoverPort, err)
		return
	}
	s.mu.Lock()
	s.udp = conn
	s.mu.Unlock()
	go s.serveDiscovery(conn)
}

// stopDiscovery 关掉应答口。可以被调多次（到期回调和 Stop 都会来一下）。
func (s *Session) stopDiscovery() {
	s.mu.Lock()
	conn := s.udp
	s.udp = nil
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// UDPListening 报告局域网发现口起没起来。
//
// 抢不到端口时它是 false：这时浏览器链接照常能用，只是别的 Baozi 没法用短码
// 摸到本机。界面上不提示——这是"同机开了两个 Baozi"才会遇到的边角情况。
func (s *Session) UDPListening() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.udp != nil
}

func (s *Session) serveDiscovery(conn *net.UDPConn) {
	buf := make([]byte, 256)
	for {
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		msg := string(buf[:n])
		if !strings.HasPrefix(msg, discoverAsk) {
			continue
		}
		// 这里**不能**走 checkToken：它会累加失败计数并最终熔断共享，
		// 那样局域网里任何一个扫描器广播几十次错码，就能把别人的分享停掉。
		// 发现口只做等值比较，不记账。
		if NormalizeCode(strings.TrimPrefix(msg, discoverAsk)) != s.token {
			continue
		}
		reply := fmt.Sprintf("%s%s %d", discoverTell, s.token, s.port)
		_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
		_, _ = conn.WriteToUDP([]byte(reply), addr)
	}
}

// Peer 是局域网里响应了某个短码的一台机器。
type Peer struct {
	IP   string
	Port int
}

// Addr 返回 "ip:port"。
func (p Peer) Addr() string { return net.JoinHostPort(p.IP, strconv.Itoa(p.Port)) }

// Discover 在局域网里找持有 code 的 Baozi。
//
// 广播发四轮（每轮隔 120ms，UDP 会丢），谁先回就算谁的；同一台机器只留一条。
//
// 本机自己的应答**不滤掉**：单机试一下（一边分享一边接收）是最常见的验证方式，
// 滤掉的话用户输码之后只会看到"局域网里没找到"，白折腾一趟。用户既然主动输了
// 这个码，把东西收下来就是他要的结果。
func Discover(ctx context.Context, code string, timeout time.Duration) ([]Peer, error) {
	if !Valid(code) {
		return nil, fmt.Errorf("短码不合法：%q", code)
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	// 广播要往每块在用网卡各发一份，不能只发 255.255.255.255：系统对受限广播
	// 只按路由表挑一块网卡发出去，机器有 VMware / VPN / 双网卡时，另一块网卡上的
	// 设备永远收不到，表现就是"同一局域网却提示没找到"。
	targets := broadcastTargets()
	msg := []byte(discoverAsk + code)
	deadline := time.Now().Add(timeout)

	// 发四轮：一轮很可能撞上对方正好在处理别的包。
	go func() {
		for i := 0; i < 4; i++ {
			_ = conn.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
			for _, ip := range targets {
				_, _ = conn.WriteToUDP(msg, &net.UDPAddr{IP: ip, Port: discoverPort})
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(120 * time.Millisecond):
			}
		}
	}()

	seen := map[string]bool{}
	var peers []Peer
	buf := make([]byte, 256)
	for {
		if time.Now().After(deadline) {
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(time.Until(deadline)))
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				break
			}
			return peers, nil
		}
		p, ok := parseTell(string(buf[:n]), code)
		if !ok {
			continue
		}
		// 回包的源地址就是发送方：IP 从来源报文里取，不信应答里自报的。
		p.IP = addr.IP.String()
		if seen[p.Addr()] {
			continue
		}
		seen[p.Addr()] = true
		peers = append(peers, p)
		// 同一个码在局域网里只可能有一个发送方，收到就走：不用等满超时，
		// 局域网这条路才快得起来（同网段通常几十毫秒就有回音）。
		break
	}
	if len(peers) == 0 {
		return nil, ErrNotFound
	}
	return peers, nil
}

// broadcastTargets 返回这次发现要发的全部广播地址：255.255.255.255 加上
// 每块在用 IPv4 网卡的子网定向广播（如 192.168.1.255）。
func broadcastTargets() []net.IP {
	out := []net.IP{net.IPv4bcast}
	seen := map[string]bool{net.IPv4bcast.String(): true}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if b := subnetBroadcast(ipnet); b != nil && !seen[b.String()] {
				seen[b.String()] = true
				out = append(out, b)
			}
		}
	}
	return out
}

// subnetBroadcast 把 "IP + 掩码" 算成子网定向广播地址；不是 IPv4 就返回 nil。
func subnetBroadcast(ipnet *net.IPNet) net.IP {
	ip4 := ipnet.IP.To4()
	if ip4 == nil || ip4.IsUnspecified() {
		return nil
	}
	mask := ipnet.Mask
	if len(mask) == net.IPv6len {
		mask = mask[12:]
	}
	if len(mask) != 4 {
		return nil
	}
	// /32（点对点、VPN 虚拟口）没有"子网广播"，算出来的就是它自己，别发。
	if ones, bits := mask.Size(); bits == 32 && ones >= 31 {
		return nil
	}
	b := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		b[i] = ip4[i] | ^mask[i]
	}
	return b
}

// ErrNotFound 表示局域网里没人认这个短码。
var ErrNotFound = errors.New("局域网里没找到这个短码")

// parseTell 解析应答，顺便校验它回的码跟我们要的一样：
// 广播是喊给全网的，别人的回答也会到这个口上。
func parseTell(msg, want string) (Peer, bool) {
	if !strings.HasPrefix(msg, discoverTell) {
		return Peer{}, false
	}
	fields := strings.Fields(strings.TrimPrefix(msg, discoverTell))
	if len(fields) != 2 {
		return Peer{}, false
	}
	if NormalizeCode(fields[0]) != want {
		return Peer{}, false
	}
	port, err := strconv.Atoi(fields[1])
	if err != nil || port <= 0 || port > 65535 {
		return Peer{}, false
	}
	return Peer{Port: port}, true
}

// Ack 告诉持有 code 的那台机器："东西我已经取到了"。
//
// 走局域网 HTTP，不经过任何服务器。它唯一的作用是让跨网发送方别在信令上白等：
// 对方既然已经从局域网取走了，那边还挂着一个"等对方进来"的循环。
// 本机测试时对方就是自己，这一声也一样有意义。
func Ack(ctx context.Context, p Peer, code string) error {
	u := fmt.Sprintf("http://%s/s/%s/ack", p.Addr(), url.PathEscape(code))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	// 局域网内的一个 GET，3 秒足够；挂着不放会让接收方停在"快完成了"上。
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("对方返回 HTTP %d", resp.StatusCode)
	}
	// 响应体只有一个 {"ok":true}，读掉即可，不解析。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
	return nil
}

// RemoteItem 是对方列出来的一项。
type RemoteItem struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Dir  bool   `json:"dir"`
}

// Remote 是对方这台机器上这次分享的全貌。
type Remote struct {
	Code  string       `json:"code"`
	Text  string       `json:"text"`
	Items []RemoteItem `json:"items"`
}

// Entry 是目录展开后的一个文件。
type Entry struct {
	Rel  string `json:"rel"`
	Size int64  `json:"size"`
}

// Progress 是拉取的进度（对端只推文件，所以粒度是字节）。
type Progress struct {
	Done  int64
	Total int64
	File  string
}

// Base 拼出这个 peer 的根地址。
func (p Peer) Base(code string) string {
	return fmt.Sprintf("http://%s/s/%s/", p.Addr(), url.PathEscape(code))
}

// FetchList 问对方这次都分享了什么（含那段顺带的文本）。
func FetchList(ctx context.Context, p Peer, code string) (Remote, error) {
	var out Remote
	err := getJSON(ctx, p, code, "api", &out)
	if err != nil {
		return out, err
	}
	return out, nil
}

// FetchDir 展开对方分享的一个目录（递归，只给文件）。
func FetchDir(ctx context.Context, p Peer, code, name string) ([]Entry, error) {
	var out []Entry
	err := getJSON(ctx, p, code, "ls/"+url.PathEscape(name), &out)
	return out, err
}

func getJSON(ctx context.Context, p Peer, code, rest string, dst any) error {
	u := fmt.Sprintf("http://%s/s/%s/%s", p.Addr(), url.PathEscape(code), rest)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("对方返回 HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(dst)
}

// Pull 把对方分享的东西拉到 dir 里。
//
// 目录会保留结构（和跨网那条路一致）；每个文件落盘前先建父目录。进度按字节
// 累计，onProgress 可能被调很多次，调用方自己限流。
func Pull(ctx context.Context, p Peer, code, dir string, onProgress func(Progress), onText func(string)) ([]string, error) {
	if dir == "" {
		return nil, errors.New("还没选保存位置")
	}
	remote, err := FetchList(ctx, p, code)
	if err != nil {
		return nil, err
	}
	if remote.Text != "" && onText != nil {
		onText(remote.Text)
	}
	if len(remote.Items) == 0 {
		return nil, errors.New("对方还没有选择要分享的东西")
	}

	var total int64
	for _, it := range remote.Items {
		total += it.Size
	}
	prog := Progress{Total: total}

	var saved []string
	for _, it := range remote.Items {
		dst := filepath.Join(dir, it.Name)
		if it.Dir {
			entries, err := FetchDir(ctx, p, code, it.Name)
			if err != nil {
				return saved, fmt.Errorf("列出目录 %s 失败：%w", it.Name, err)
			}
			for _, e := range entries {
				full := filepath.Join(dst, filepath.FromSlash(e.Rel))
				rest := fmt.Sprintf("f/%s/%s", url.PathEscape(it.Name), escapePath(e.Rel))
				if err := pullFile(ctx, p, code, rest, full, &prog, it.Name+"/"+e.Rel, onProgress); err != nil {
					return saved, err
				}
			}
			saved = append(saved, dst)
			continue
		}
		rest := "d/" + url.PathEscape(it.Name)
		if err := pullFile(ctx, p, code, rest, dst, &prog, it.Name, onProgress); err != nil {
			return saved, err
		}
		saved = append(saved, dst)
	}
	return saved, nil
}

func pullFile(ctx context.Context, p Peer, code, rest, dst string, prog *Progress, label string, onProgress func(Progress)) error {
	u := fmt.Sprintf("http://%s/s/%s/%s", p.Addr(), url.PathEscape(code), rest)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("下载 %s 失败：%w", label, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 %s 失败：对方返回 HTTP %d", label, resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// 先写同目录的临时文件，收完再改名：中途断了不会在目标目录留半个文件。
	tmp := dst + ".baozipart"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	buf := make([]byte, 64<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				os.Remove(tmp)
				return werr
			}
			prog.Done += int64(n)
			if onProgress != nil {
				onProgress(Progress{Done: prog.Done, Total: prog.Total, File: label})
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(tmp)
			return fmt.Errorf("下载 %s 中断：%w", label, rerr)
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// escapePath 把 a/b/c 这种相对路径逐段转义，保留分隔斜杠。
func escapePath(rel string) string {
	segs := strings.Split(rel, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// ---- 服务端：给"Baozi 内部接收"用的接口 ----
//
// 浏览器那条路只认 HTML，Baozi 拉取要的是能算进度的清单，所以多两个只读接口：
//   GET /s/<码>/api          顶层清单 + 那段文本
//   GET /s/<码>/ls/<名>      某个目录的递归文件列表
//   GET /s/<码>/f/<名>/<rel> 目录里的单个文件

func (s *Session) handleAPI(w http.ResponseWriter, _ *http.Request) {
	items := s.Items()
	out := Remote{Code: s.token, Text: s.Text(), Items: make([]RemoteItem, 0, len(items))}
	for _, it := range items {
		out.Items = append(out.Items, RemoteItem{Name: it.Name, Size: it.Size, Dir: it.Dir})
	}
	writeJSON(w, out)
}

func (s *Session) handleList(w http.ResponseWriter, name string) {
	root, ok := s.dirItem(name)
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var out []Entry
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		out = append(out, Entry{Rel: filepath.ToSlash(rel), Size: info.Size()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Rel < out[j].Rel })
	writeJSON(w, out)
}

func (s *Session) handleFileIn(w http.ResponseWriter, r *http.Request, rest string) {
	name, rel, ok := strings.Cut(rest, "/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	root, found := s.dirItem(name)
	if !found {
		http.NotFound(w, r)
		return
	}
	// 目录穿越防护：清干净之后必须还在 root 里面。
	full := filepath.Join(root, filepath.FromSlash(rel))
	if !strings.HasPrefix(full, filepath.Clean(root)+string(os.PathSeparator)) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", contentDisposition(filepath.Base(full)))
	http.ServeContent(w, r, filepath.Base(full), st.ModTime(), f)
}

// dirItem 按名字找共享列表里的目录项，返回它的绝对路径。
func (s *Session) dirItem(name string) (string, bool) {
	for _, it := range s.Items() {
		if it.Name == name && it.Dir {
			return it.Path, true
		}
	}
	return "", false
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}
