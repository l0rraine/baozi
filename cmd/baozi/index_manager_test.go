package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"baozi/internal/config"
	"baozi/internal/history"
	"baozi/internal/index"
)

func TestEmptyRootsRejected(t *testing.T) {
	a := testApp(t)
	s := &settingsWindow{app: a, roots: "  \n  "}
	s.save()
	if !strings.Contains(s.message, "至少") || len(a.cfg.Index.Roots) != 1 {
		t.Fatal(s.message, a.cfg.Index.Roots)
	}
	if _, err := os.Stat(a.cfgPath); !os.IsNotExist(err) {
		t.Fatal("不应写入配置")
	}
}

func TestScanCommitOrder(t *testing.T) {
	a := testApp(t)
	path := filepath.Join(a.dataDir, "index.bin")
	first := a.beginScan()
	defer a.scanWG.Done()
	old := scopeIndex()
	tmp, err := index.Stage(path, old, []string{"old"})
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmp)
	second := a.beginScan()
	defer a.scanWG.Done()
	current := scopeIndex()
	next, err := index.Stage(path, current, []string{"new"})
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(next)
	if err = a.commitScan(second, current, next, path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.commitScan(first, old, tmp, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || a.cat.Load() != current || string(after) != string(before) {
		t.Fatal("旧任务覆盖了新快照")
	}
	a.stopScans()
	if second.Err() == nil || a.beginScan() != nil {
		t.Fatal("关闭后仍在扫描")
	}
}

func BenchmarkSearchMillion(b *testing.B) {
	h, err := history.Open(filepath.Join(b.TempDir(), "history.json"), 50, 0)
	if err != nil {
		b.Fatal(err)
	}
	a := application{cfg: config.Default(), hist: h}
	builder := index.NewBuilder(1000001)
	root := builder.Add("C:/", -1, index.KindDir, 0, 0)
	for i := 0; i < 1000000; i++ {
		builder.Add(fmt.Sprintf("document-%06d.txt", i), root, index.KindFile, 1, 0)
	}
	a.cat.Store(builder.Table())
	for _, q := range []string{"999999", "missing", "doc"} {
		b.Run(q, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				results := a.searchAll(q)
				if (q == "missing") != (len(results) == 0) {
					b.Fatal(q, len(results))
				}
			}
		})
	}
}
