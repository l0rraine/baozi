package update

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// DownloadWithProgress 要把已下字节和总长度报出来，最后一次回调必须等于完整大小。
func TestDownloadWithProgress(t *testing.T) {
	payload := strings.Repeat("baozi-", 50000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "update.zip")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var calls int
	var lastDone, lastTotal int64
	n, err := DownloadWithProgress(ctx, srv.URL, dst, func(done, total int64) {
		calls++
		lastDone, lastTotal = done, total
	})
	if err != nil {
		t.Fatalf("下载失败：%v", err)
	}
	if n != lastDone || lastDone != int64(len(payload)) {
		t.Fatalf("n=%d lastDone=%d，期望 %d", n, lastDone, len(payload))
	}
	if lastTotal != int64(len(payload)) {
		t.Fatalf("总长度 = %d，期望 %d", lastTotal, len(payload))
	}
	if calls == 0 {
		t.Fatal("进度回调一次都没来")
	}
	got, err := os.ReadFile(dst)
	if err != nil || len(got) != len(payload) {
		t.Fatalf("落盘文件不对：len=%d err=%v", len(got), err)
	}
}

// TestDownloadRealRelease 不是常规单测：设了 BAOZI_UPD_URL 才会跑。
// 用来验"走代理真的能下回来、下回来的包真能解出三个 exe"这半条链路 ——
// 单测里没法伪造 GitHub 的网络行为。
func TestDownloadRealRelease(t *testing.T) {
	url := os.Getenv("BAOZI_UPD_URL")
	if url == "" {
		t.Skip("未设置 BAOZI_UPD_URL")
	}
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "update.zip")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	n, err := Download(ctx, url, zipPath)
	if err != nil {
		t.Fatalf("下载失败：%v", err)
	}
	t.Logf("下载 %d 字节，代理=%s", n, ProxySummary())
	if n < 1<<20 {
		t.Fatalf("包只有 %d 字节，不像安装包", n)
	}

	stage := filepath.Join(dir, "stage")
	got, err := ExtractZip(zipPath, stage)
	if err != nil {
		t.Fatalf("解压失败：%v", err)
	}
	t.Logf("解出：%v", got)
	for _, n := range RequiredFiles {
		fi, err := os.Stat(filepath.Join(stage, n))
		if err != nil {
			t.Fatalf("%s 没解出来：%v", n, err)
		}
		if fi.Size() < 1<<20 {
			t.Fatalf("%s 只有 %d 字节", n, fi.Size())
		}
	}
}

// 中途断线后自动从 .part 续传，不从头重来；恢复那一轮的进度直接从断点起算。
func TestDownloadResumesAfterInterruption(t *testing.T) {
	payload := []byte(strings.Repeat("baozi-resume-", 20000))
	cut := len(payload) / 3
	var reqs atomic.Int32
	var gotRange, gotIfRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if rng := r.Header.Get("Range"); rng != "" {
			gotRange = rng
			gotIfRange = r.Header.Get("If-Range")
			start, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-"))
			if err != nil || start < 0 || start > len(payload) {
				t.Errorf("Range 不对：%q", rng)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)-start))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start:])
			return
		}
		// 第一次只发前 cut 字节就断掉：声明的长度比实际多，客户端会报 unexpected EOF。
		w.Header().Set("Connection", "close")
		_, _ = w.Write(payload[:cut])
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "update.zip")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var resumedFirst int64
	n, err := DownloadWithProgress(ctx, srv.URL, dst, func(done, total int64) {
		if reqs.Load() >= 2 && resumedFirst == 0 {
			resumedFirst = done
		}
	})
	if err != nil {
		t.Fatalf("断点续传失败：%v", err)
	}
	if reqs.Load() != 2 {
		t.Fatalf("期望断一次后重连一次，实际请求 %d 次", reqs.Load())
	}
	if gotRange != fmt.Sprintf("bytes=%d-", cut) || gotIfRange != `"v1"` {
		t.Fatalf("续传请求不对：Range=%q If-Range=%q", gotRange, gotIfRange)
	}
	if resumedFirst < int64(cut) {
		t.Fatalf("续传第一轮进度没从断点起算：%d < %d", resumedFirst, cut)
	}
	if n != int64(len(payload)) {
		t.Fatalf("n=%d，期望 %d", n, len(payload))
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("拼回来的内容不对：len=%d err=%v", len(got), err)
	}
	if _, err := os.Stat(dst + ".part"); err == nil {
		t.Fatal("成功后 .part 该删掉")
	}
	if _, err := os.Stat(dst + ".meta"); err == nil {
		t.Fatal("成功后 .meta 该删掉")
	}
}

// 远端 asset 换了版本时 If-Range 会失效：服务器回 200 全量，不能把新旧字节拼一起。
func TestDownloadRestartsWhenETagChanges(t *testing.T) {
	oldBody := []byte(strings.Repeat("OLD-", 10000))
	newBody := []byte(strings.Repeat("NEW-", 12000))
	var reqs int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs++
		w.Header().Set("ETag", `"v2"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(newBody)))
		if r.Header.Get("If-Range") == `"v1"` {
			// 校验值不匹配：按 HTTP 语义忽略 Range，回 200 全量。
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(newBody)
			return
		}
		if r.Header.Get("Range") != "" {
			_, _ = w.Write(oldBody[len(oldBody)/2:])
			return
		}
		_, _ = w.Write(oldBody[:len(oldBody)/2])
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "update.zip")
	// 造一个"上一版"的断点
	part := []byte(oldBody[:len(oldBody)/2])
	if err := os.WriteFile(dst+".part", part, 0o644); err != nil {
		t.Fatal(err)
	}
	writePartMeta(dst+".meta", partMeta{URL: srv.URL, ETag: `"v1"`})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Download(ctx, srv.URL, dst); err != nil {
		t.Fatalf("下载失败：%v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != string(newBody) {
		t.Fatalf("版本变了却拼了旧字节：len=%d err=%v", len(got), err)
	}
	if reqs != 1 {
		t.Fatalf("期望一次 200 全量重下，实际 %d 次请求", reqs)
	}
}

// .part 已经下满时服务器回 416，直接扶正，不必再传一遍。
func TestDownload416CompletesPart(t *testing.T) {
	payload := []byte("already-complete-part")
	var reqs int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs++
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(payload)))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "update.zip")
	if err := os.WriteFile(dst+".part", payload, 0o644); err != nil {
		t.Fatal(err)
	}
	writePartMeta(dst+".meta", partMeta{URL: srv.URL, ETag: `"v1"`})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	n, err := Download(ctx, srv.URL, dst)
	if err != nil {
		t.Fatalf("416 应该直接完成：%v", err)
	}
	if n != int64(len(payload)) || reqs != 1 {
		t.Fatalf("n=%d reqs=%d", n, reqs)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != string(payload) {
		t.Fatalf("内容不对：%q", got)
	}
}

// 5xx 自动退避重试；404 不重试，直接报错。
func TestDownloadRetriesServerErrors(t *testing.T) {
	payload := []byte("retry-me")
	var reqs int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs++
		if reqs == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "update.zip")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := Download(ctx, srv.URL, dst); err != nil {
		t.Fatalf("503 后应重试成功：%v", err)
	}
	if reqs != 2 {
		t.Fatalf("期望 2 次请求，实际 %d", reqs)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer bad.Close()
	if _, err := Download(ctx, bad.URL, filepath.Join(t.TempDir(), "x.zip")); err == nil {
		t.Fatal("404 应该报错")
	}
	if reqs != 3 {
		t.Fatalf("404 不该重试，实际请求总数 %d", reqs)
	}
}

func TestParseContentRangeStart(t *testing.T) {
	cases := []struct {
		in    string
		start int64
		total int64
		ok    bool
	}{
		{"bytes 100-199/200", 100, 200, true},
		{"bytes 100-199/*", 100, -1, true},
		{"bytes */200", -1, 200, true},
		{"BYTES 0-9/10", 0, 10, true},
		{"", 0, 0, false},
		{"items 1-2/3", 0, 0, false},
		{"bytes abc-def/10", 0, 0, false},
	}
	for _, c := range cases {
		s, tot, ok := parseContentRangeStart(c.in)
		if ok != c.ok || (ok && (s != c.start || tot != c.total)) {
			t.Errorf("parseContentRangeStart(%q) = %d,%d,%v；想要 %d,%d,%v", c.in, s, tot, ok, c.start, c.total, c.ok)
		}
	}
}

// 缓存路径按 URL 区分，清理只动自己家过期的文件。
func TestCachePathAndPrune(t *testing.T) {
	dir := t.TempDir()
	a := CachePath(dir, "https://example.com/v1.zip")
	b := CachePath(dir, "https://example.com/v2.zip")
	if a == b {
		t.Fatal("不同下载地址不该共用缓存")
	}
	if filepath.Dir(a) != dir || !strings.HasPrefix(filepath.Base(a), "baozi-") {
		t.Fatalf("缓存路径不对：%s", a)
	}
	old := filepath.Join(dir, "baozi-old.zip.part")
	fresh := filepath.Join(dir, "baozi-fresh.zip.part")
	other := filepath.Join(dir, "unrelated.txt")
	for _, p := range []string{old, fresh, other} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	PruneCache(dir, downloadMaxAge)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("过期缓存没删掉")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("新缓存不该被删")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("无关文件不该被删")
	}
}

// 真实 GitHub Range/If-Range 验证（同样只在设了 BAOZI_UPD_URL 时跑）：
// 先只抓前 1MB 存成断点，再让 Download 接着下完并解出三个 exe。
func TestDownloadRealReleaseResume(t *testing.T) {
	url := os.Getenv("BAOZI_UPD_URL")
	if url == "" {
		t.Skip("未设置 BAOZI_UPD_URL")
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", "baozi-updater")
	req.Header.Set("Range", "bytes=0-1048575")
	resp, err := Client().Do(req)
	if err != nil {
		t.Fatalf("探测 Range 失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("GitHub 没回 206，实际 %d", resp.StatusCode)
	}
	_, total, ok := parseContentRangeStart(resp.Header.Get("Content-Range"))
	if !ok || total <= 0 {
		t.Fatalf("Content-Range 解析失败：%q", resp.Header.Get("Content-Range"))
	}
	prefix, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "update.zip")
	if err := os.WriteFile(dst+".part", prefix, 0o644); err != nil {
		t.Fatal(err)
	}
	writePartMeta(dst+".meta", partMeta{
		URL: url, ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"),
	})
	t.Logf("断点 %d/%d 字节，ETag=%s", len(prefix), total, resp.Header.Get("ETag"))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	n, err := Download(ctx, url, dst)
	if err != nil {
		t.Fatalf("续传失败：%v", err)
	}
	if n != total {
		t.Fatalf("续传后 %d 字节，期望 %d", n, total)
	}
	if _, err := ExtractZip(dst, filepath.Join(t.TempDir(), "stage")); err != nil {
		t.Fatalf("续传包解压失败：%v", err)
	}
}
