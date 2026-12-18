package main

import (
	"testing"
)

// Task 161（kernel-first-use-hardening）：IPCHECK_MAX_NODE_CONCURRENCY 必须
// 统一规范化到 1–32，并且**同一个有效值**传给 Runner（真实并发）与
// api.Options.MaxNodeConcurrency（API/meta 显示）。规范化点收敛到一个函数
//（resolveNodeConcurrency），装配处把它的输出同时喂给两处（main.go 单一变量），
// 两个消费端永远不会打架；check.Runner.SetMaxNodeConcurrency 对 1–32 的输入
// 是恒等的（其越界钳制只是兜底，不再参与实际取值）。
//
// 覆盖场景：默认（无环境覆盖）、合法值、非法值、非正值、超上限 33 与 100。
func TestNodeConcurrencyFromEnvNormalizedTo1to32(t *testing.T) {
	const settingDefault = 12 // settings.Default().Run.NodeConcurrency

	cases := []struct {
		name string
		raw  string // 环境变量原文；"" 表示未设置
		want int
	}{
		{name: "默认-未设置环境变量", raw: "", want: settingDefault},
		{name: "合法值-7", raw: "7", want: 7},
		{name: "下界-1", raw: "1", want: 1},
		{name: "上界-32", raw: "32", want: 32},
		{name: "非法值-abc-回退设置值", raw: "abc", want: settingDefault},
		{name: "非正值-0-回退设置值", raw: "0", want: settingDefault},
		{name: "负值--3-回退设置值", raw: "-3", want: settingDefault},
		{name: "超上限-33-钳为32", raw: "33", want: 32},
		{name: "超上限-100-钳为32", raw: "100", want: 32},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("IPCHECK_MAX_NODE_CONCURRENCY", tc.raw)
			got := resolveNodeConcurrency(settingDefault)
			if got != tc.want {
				t.Fatalf("IPCHECK_MAX_NODE_CONCURRENCY=%q 应规范化为 %d，实际 %d", tc.raw, tc.want, got)
			}
			if got < 1 || got > 32 {
				t.Fatalf("规范化结果必须落在 1–32，实际 %d", got)
			}
		})
	}
}

// 装配一致性：resolveNodeConcurrency 的输出对 Runner 是恒等的（Runner 的
// SetMaxNodeConcurrency 对 1–32 输入不改变值），因此「API/meta 显示值」与
// 「Runner 真实并发」在装配点共用同一变量后必然完全一致。
func TestResolvedConcurrencyIsIdempotentForRunnerClamp(t *testing.T) {
	t.Setenv("IPCHECK_MAX_NODE_CONCURRENCY", "100")
	resolved := resolveNodeConcurrency(12)
	if resolved != 32 {
		t.Fatalf("100 应钳为 32，实际 %d", resolved)
	}
	// Runner 钳制语义的镜像（1–32 恒等、其余夹回边界）：对规范化输出必须是恒等。
	for _, v := range []int{1, 7, 12, 32} {
		if clamped := clampTo1to32(v); clamped != v {
			t.Fatalf("规范化值 %d 在 Runner 钳制语义下应保持不变，实际 %d", v, clamped)
		}
	}
}
