package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
