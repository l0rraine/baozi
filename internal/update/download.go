package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Client 是所有更新相关请求共用的 HTTP 客户端：代理按 ProxyFunc 解析，
// 拨号/握手/等响应各有一段超时。
//
// 共用一个 client 是为了复用连接池 —— 检查更新和随后下载 zip 打的是同一台主机，
// 第二次请求就不用再握手一次。
var sharedClient = &http.Client{
	Transport: &http.Transport{
		Proxy: ProxyFunc(),
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ForceAttemptHTTP2:     true,
	},
}

// Client 返回这个共用客户端。
func Client() *http.Client { return sharedClient }

// Download 把 url 的内容下载到 dst。先写 .part 再改名：
// 中途断了不会留下一个"看起来完整"的半个 zip。
func Download(ctx context.Context, rawurl, dst string) (int64, error) {
	return DownloadWithProgress(ctx, rawurl, dst, nil)
}

// 断点续传的参数。GitHub 下载偶尔会断在半路：每次重来都从 0 开始，慢网下
// 很容易反复卡在同一处；把 .part 留在磁盘上，下次用 Range 接着下。
const (
	downloadMinRetry = 500 * time.Millisecond
	downloadMaxRetry = 6 * time.Second
	downloadAttempts = 8
	downloadMaxAge   = 7 * 24 * time.Hour
)

// errRestart 表示服务器返回的内容和我们手上的 .part 对不上，只能清空重下。
var errRestart = errors.New("断点数据不匹配，从头重下")

// partMeta 记 .part 对应的远端版本，用来发 If-Range：
// 万一 GitHub 上同名的 asset 被换过，服务器会返回 200 全量，避免新旧字节拼接。
type partMeta struct {
	URL          string `json:"url"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"last_modified,omitempty"`
}

// DownloadWithProgress 和 Download 一样，另把已下载字节数与总字节数（未知时
// 为 -1）报给 onProgress。回调按 100ms 节流并保证在结束前至少报一次；
// onProgress 可以为 nil。
//
// 断点续传：
//   - 成功前一直写 dst+".part"，同时把 ETag/Last-Modified 记在 dst+".meta"；
//   - 失败时**保留**这两个文件，下次（包括重启程序后）从这里接着下；
//   - 重下前用 If-Range 校验远端版本，不匹配就服务器回 200，自动从 0 重下；
//   - 网络抖动、5xx、429 自动退避重试，受 ctx 总时限约束。
func DownloadWithProgress(ctx context.Context, rawurl, dst string, onProgress func(done, total int64)) (int64, error) {
	if rawurl == "" {
		return 0, errors.New("没有下载地址")
	}
	partPath := dst + ".part"
	metaPath := dst + ".meta"

	meta := readPartMeta(metaPath, rawurl)
	start := resumablePartSize(partPath, meta, rawurl)
	delay := downloadMinRetry
	restarts := 0

	for attempt := 1; ; attempt++ {
		done, _, err := downloadAttempt(ctx, rawurl, partPath, &meta, start, onProgress)
		if err == nil {
			// 下完才把 .part 扶正，并把校验元数据收掉。
			if rerr := os.Rename(partPath, dst); rerr != nil {
				return done, rerr
			}
			_ = os.Remove(metaPath)
			return done, nil
		}
		if errors.Is(err, errRestart) {
			// 服务器不认这个断点（Content-Range 起点不符 / 已下载超过总长）：
			// 清掉旧 .part 立刻从 0 再来，不占退避等待。
			restarts++
			_ = os.Remove(partPath)
			_ = os.Remove(metaPath)
			meta = partMeta{URL: rawurl}
			start = 0
			if restarts <= 2 {
				continue
			}
			return done, err
		}
		if ctx.Err() != nil {
			return done, err
		}
		if attempt >= downloadAttempts || !retryable(err) {
			return done, err
		}
		// 失败也可能已经多写了几百 KB：下一轮按磁盘上的真实大小继续。
		start = resumablePartSize(partPath, meta, rawurl)
		select {
		case <-ctx.Done():
			return done, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, downloadMaxRetry)
	}
}

// downloadAttempt 跑一次请求。返回值里的 done 是累计字节（含已有断点）。
func downloadAttempt(ctx context.Context, rawurl, partPath string, meta *partMeta, start int64, onProgress func(done, total int64)) (int64, int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return start, 0, err
	}
	req.Header.Set("User-Agent", "baozi-updater")
	req.Header.Set("Accept", "application/octet-stream")
	if start > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
		if meta.ETag != "" {
			req.Header.Set("If-Range", meta.ETag)
		} else if meta.LastModified != "" {
			req.Header.Set("If-Range", meta.LastModified)
		}
	}

	resp, err := sharedClient.Do(req)
	if err != nil {
		return start, 0, err
	}
	defer resp.Body.Close()

	total := resp.ContentLength
	var appendMode bool
	switch resp.StatusCode {
	case http.StatusOK:
		// 服务器没给 206（首次下载、或 If-Range 判定文件变了）：从头下。
		start = 0
	case http.StatusPartialContent:
		gotStart, crTotal, ok := parseContentRangeStart(resp.Header.Get("Content-Range"))
		if !ok || gotStart != start {
			return start, 0, errRestart
		}
		if crTotal > 0 {
			total = crTotal
		} else if total >= 0 {
			total += start
		}
		appendMode = true
	case http.StatusRequestedRangeNotSatisfiable:
		// 断点已经下完了（或超过远端长度）：校验长度后直接扶正。
		_, crTotal, ok := parseContentRangeStart(resp.Header.Get("Content-Range"))
		if st, serr := os.Stat(partPath); ok && serr == nil && crTotal > 0 && st.Size() == crTotal {
			return st.Size(), crTotal, nil
		}
		return start, 0, errRestart
	default:
		return start, 0, &httpStatusError{code: resp.StatusCode}
	}

	// 记下这一版的校验值：哪怕这次传输中途断掉，下一次也能确认断点仍然有效。
	meta.URL = rawurl
	if v := resp.Header.Get("ETag"); v != "" {
		meta.ETag = v
	}
	if v := resp.Header.Get("Last-Modified"); v != "" {
		meta.LastModified = v
	}
	writePartMeta(partPath+".meta", *meta)

	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return start, total, err
	}
	done := start
	last := time.Time{}
	w := writerFunc(func(p []byte) (int, error) {
		n, err := out.Write(p)
		done += int64(n)
		if onProgress != nil && (last.IsZero() || time.Since(last) >= 100*time.Millisecond) {
			last = time.Now()
			onProgress(done, total)
		}
		return n, err
	})
	if onProgress != nil {
		// 续传时先把已有的进度报出去，界面不会从 0 突然跳到中段。
		onProgress(done, total)
	}
	_, copyErr := io.Copy(w, resp.Body)
	if onProgress != nil {
		onProgress(done, total)
	}
	closeErr := out.Close()
	if copyErr != nil {
		// 不删 .part：断在哪就留到哪，下一轮从这儿续。
		return done, total, copyErr
	}
	if closeErr != nil {
		return done, total, closeErr
	}
	if total > 0 && done != total {
		// 服务器提前关了连接，内容不完整；保留断点，下一轮补齐。
		return done, total, fmt.Errorf("下载中断：已收 %d/%d 字节", done, total)
	}
	return done, total, nil
}

// resumablePartSize 返回可以续传的 .part 字节数；没有有效校验信息时返回 0。
func resumablePartSize(partPath string, meta partMeta, rawurl string) int64 {
	if meta.URL != rawurl || (meta.ETag == "" && meta.LastModified == "") {
		return 0
	}
	st, err := os.Stat(partPath)
	if err != nil {
		return 0
	}
	return st.Size()
}

func readPartMeta(path, rawurl string) partMeta {
	b, err := os.ReadFile(path)
	if err != nil {
		return partMeta{URL: rawurl}
	}
	var m partMeta
	if err := json.Unmarshal(b, &m); err != nil || m.URL != rawurl {
		return partMeta{URL: rawurl}
	}
	return m
}

func writePartMeta(path string, m partMeta) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

// parseContentRangeStart 解析 Content-Range，返回起点和总长（未知为 -1）。
// "bytes */200" 这种没有区间的响应，起点返回 -1。
func parseContentRangeStart(s string) (start, total int64, ok bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(strings.ToLower(s), "bytes ") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(s[len("bytes "):])
	total = -1
	if i := strings.IndexByte(spec, '/'); i >= 0 {
		t := strings.TrimSpace(spec[i+1:])
		if t != "*" {
			n, err := strconv.ParseInt(t, 10, 64)
			if err != nil {
				return 0, 0, false
			}
			total = n
		}
		spec = strings.TrimSpace(spec[:i])
	}
	if spec == "*" {
		return -1, total, true
	}
	i := strings.IndexByte(spec, '-')
	if i < 0 {
		return 0, 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(spec[:i]), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return n, total, true
}

// retryable 判断这次失败值不值得再试：连接断、读超时、5xx/429 属于网络抖动；
// 400/403/404 这类是实打实的错误，再敲也没用。
func retryable(err error) bool {
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		c := statusErr.code
		return c == http.StatusRequestTimeout || c == http.StatusTooManyRequests || c >= 500
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	return true
}

type httpStatusError struct{ code int }

func (e *httpStatusError) Error() string { return fmt.Sprintf("下载失败：HTTP %d", e.code) }

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// ProxySummary 是给日志/诊断看的一句话：现在实际走的是哪条路。
// （"关于"页不再显示它 —— 那一页只摆一个"使用代理 地址"的复选框。）
func ProxySummary() string {
	if !UseProxy() {
		return "直连（已关掉代理）"
	}
	if u := proxyFromEnv(); u != "" {
		return "环境变量：" + u
	}
	if sys, _ := readSystemProxy(); sys != "" {
		return "系统代理：" + sys
	}
	return "直连"
}

// proxyFromEnv 把环境变量里的代理地址抠出来（只为了显示）。
func proxyFromEnv() string {
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// StageDir 建一个本次更新专用的临时目录（zip、解出来的 exe、更新脚本都放这里）。
// 用进程 id 命名：连点两次"下载并更新"也不会互相踩到对方的文件。
func StageDir() (string, error) {
	base := os.TempDir()
	dir := filepath.Join(base, fmt.Sprintf("baozi-update-%d", os.Getpid()))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// DownloadCacheDir 是跨进程复用的下载缓存目录：.part 放这里，程序重启后还能续传。
func DownloadCacheDir() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "Baozi", "downloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// CachePath 按下载地址给缓存文件起名：换版本就换文件，不会把两个版本的 .part 拼在一起。
func CachePath(dir, rawurl string) string {
	sum := sha256.Sum256([]byte(rawurl))
	return filepath.Join(dir, "baozi-"+hex.EncodeToString(sum[:8])+".zip")
}

// PartSize 报手上已经攒了多少字节的断点，给界面显示"续传"用。
func PartSize(dst string) int64 {
	if st, err := os.Stat(dst + ".part"); err == nil {
		return st.Size()
	}
	return 0
}

// PruneCache 清掉超过 maxAge 没动过的缓存文件（含 .part / .meta），
// 免得反复更新或反复中断把磁盘堆满。只动本程序 "baozi-" 前缀的文件。
func PruneCache(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "baozi-") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}
