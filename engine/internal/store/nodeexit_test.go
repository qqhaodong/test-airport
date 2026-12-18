package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// 出口历史是漂移判定的基线：只留最近 20 条、最新在前、按节点隔离。
func TestNodeExitHistoryKeepsLatestPerNode(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	base := time.Now().Add(-time.Hour).UTC()

	for index := 0; index < 25; index++ {
		if err := s.RecordNodeExit(ctx, NodeExit{
			NodeID:    "n1",
			RunID:     fmt.Sprintf("run_%02d", index),
			ExitIP:    fmt.Sprintf("203.0.113.%d", index),
			CheckedAt: base.Add(time.Duration(index) * time.Minute),
		}); err != nil {
			t.Fatalf("写入第 %d 条出口记录失败: %v", index, err)
		}
	}
	if err := s.RecordNodeExit(ctx, NodeExit{
		NodeID: "n2", RunID: "run_other", ExitIP: "198.51.100.1", CheckedAt: base,
	}); err != nil {
		t.Fatalf("写入另一节点出口记录失败: %v", err)
	}

	items, err := s.ListNodeExits(ctx, "n1", 0)
	if err != nil {
		t.Fatalf("读取出口记录失败: %v", err)
	}
	if len(items) != maxExitHistoryPerNode {
		t.Fatalf("每节点应只保留 %d 条，实际 %d", maxExitHistoryPerNode, len(items))
	}
	if items[0].RunID != "run_24" || items[0].ExitIP != "203.0.113.24" {
		t.Fatalf("最新记录应排在最前，实际 %+v", items[0])
	}
	if items[len(items)-1].RunID != "run_05" {
		t.Fatalf("最老的保留记录应为 run_05，实际 %s", items[len(items)-1].RunID)
	}

	last, err := s.LastNodeExit(ctx, "n1")
	if err != nil {
		t.Fatalf("读取最近出口失败: %v", err)
	}
	if last.RunID != "run_24" {
		t.Fatalf("最近出口应来自 run_24，实际 %s", last.RunID)
	}

	other, err := s.LastNodeExit(ctx, "n2")
	if err != nil || other.ExitIP != "198.51.100.1" {
		t.Fatalf("节点之间不应串记录，实际 %+v/%v", other, err)
	}

	if _, err := s.LastNodeExit(ctx, "never-checked"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("没有记录时应返回 ErrNotFound，实际 %v", err)
	}
}

// 同一任务重复写入按覆盖处理（重跑/重试不应产生两条一模一样的基线）。
func TestNodeExitHistoryUpsertsSameRun(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	at := time.Now().UTC()
	if err := s.RecordNodeExit(ctx, NodeExit{NodeID: "n1", RunID: "run_1", ExitIP: "203.0.113.1", CheckedAt: at}); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := s.RecordNodeExit(ctx, NodeExit{NodeID: "n1", RunID: "run_1", ExitIP: "203.0.113.2", CheckedAt: at.Add(time.Second)}); err != nil {
		t.Fatalf("覆盖写入失败: %v", err)
	}
	items, err := s.ListNodeExits(ctx, "n1", 10)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(items) != 1 || items[0].ExitIP != "203.0.113.2" {
		t.Fatalf("同一任务应只留一条且取最新值，实际 %+v", items)
	}
}
