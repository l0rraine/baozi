package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"baozi/internal/share"
)

// 临时联调：局域网方式的后台信令通道能在接收方落到跨网接收时把文件送到。
func TestLANBridgeLive(t *testing.T) {
	base := os.Getenv("BAOZI_SIGNAL")
	if base == "" {
		t.Skip("没设 BAOZI_SIGNAL")
	}
	a := testApp(t)
	a.cfg.Share.Signal = base

	src := filepath.Join(t.TempDir(), "bridge.txt")
	if err := os.WriteFile(src, []byte("bridge works"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := share.StartWithCode("", time.Minute, "kx7m9q")
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Stop()
	sess.Add(src)
	sess.SetText("文本也一起")

	s := &shareWindow{app: a}
	stop := s.startLANBridge(sess)
	defer stop()

	dst := t.TempDir()
	r := &shareWindow{app: a, mode: shareRecv}
	r.net = &netShare{win: r, dir: dst, joinCode: "kx7m9q"}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		r.net.recvP2P(ctx, "kx7m9q", dst)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatalf("超时：%+v", r.net.snapshot())
	}
	sn := r.net.snapshot()
	if sn.stage != p2pDone {
		t.Fatalf("没成功：%+v", sn)
	}
	b, err := os.ReadFile(filepath.Join(dst, "bridge.txt"))
	if err != nil || string(b) != "bridge works" {
		t.Fatalf("文件不对：%v %q", err, b)
	}
	if r.net.got() != "文本也一起" {
		t.Fatalf("文本不对：%q", r.net.got())
	}
}
