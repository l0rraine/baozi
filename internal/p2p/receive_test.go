package p2p

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestIncompleteTransfer(t *testing.T) {
	const manifest = `{"type":"manifest","items":[{"path":"x","size":2}]}`
	const done = `{"type":"done","total":2}`
	for name, frames := range map[string][]string{
		"short":       {manifest, "x", done},
		"oversize":    {manifest, "xxx", done},
		"duplicate":   {manifest, manifest, done},
		"no manifest": {done},
		"wrong total": {manifest, "xx", `{"type":"done","total":1}`},
		"cancel":      {manifest, "x"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			peer := &Peer{msgs: make(chan webrtc.DataChannelMessage, 5)}
			for _, s := range frames {
				text := s[:1] == `{`
				if !text {
					s = string(make([]byte, 4)) + s
				}
				peer.msgs <- webrtc.DataChannelMessage{Data: []byte(s), IsString: text}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			if _, err := Receive(ctx, peer, dir, nil, nil); err == nil {
				t.Error("accepted incomplete transfer")
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("left partial files: %v %v", files, err)
			}
		})
	}
}

func TestPublishDuplicate(t *testing.T) {
	dir := t.TempDir()
	for _, content := range []string{"one", "two"} {
		f, err := os.CreateTemp(dir, "*.part")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteString(content); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err = publish(f.Name(), dir+"/x.txt"); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"x.txt": "one", "x (1).txt": "two"} {
		got, err := os.ReadFile(dir + "/" + name)
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
}

func TestSendNeedsConfirmation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sender, receiver := newLoopbackPair(t, ctx)
	defer sender.Close()
	defer receiver.Close()
	// 模拟旧版本：读完所有数据但不回复确认。
	go func() {
		for range 3 {
			if _, err := receiver.nextMessage(ctx); err != nil {
				return
			}
		}
		receiver.Channel().Close()
	}()
	if err := Send(ctx, sender, nil, "check", nil); err == nil || ctx.Err() != nil {
		t.Fatalf("expected missing receipt after close, got %v", err)
	}
}
