package api

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// PATCH↔PATCH 同步屏障回归（官方 v2 review 返工项）。
//
// A 的改名 PATCH 在「读快照/合并」与「条件写回」之间被屏障卡住；B 经正常
// HTTP PATCH 完整提交（停用或改频）；放行后 A 的 updated_at CAS 落空 →
// 重读最新行、只重放请求明确提交的字段。断言 B 后提交的值全部保留，
// 未提交字段不被 A 的过期快照覆盖或复活。

type patchBarrier struct {
	entered chan struct{}
	release chan struct{}
	tripped atomic.Bool
}

func newPatchBarrier() *patchBarrier {
	return &patchBarrier{entered: make(chan struct{}), release: make(chan struct{})}
}

// hook 只卡第一次进入（A 的首次尝试）；B 的 PATCH 与 A 的重试直接放行。
func (b *patchBarrier) hook(id string) {
	if b.tripped.CompareAndSwap(false, true) {
		close(b.entered)
		<-b.release
	}
}

func newPatchFixtureSchedule(t *testing.T, f *m4Fixture) store.Schedule {
	t.Helper()
	item, err := f.store.CreateSchedule(context.Background(), store.Schedule{
		Name: "原值", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	return item
}

// 缺陷①：只改名请求 A 读到 enabled=true；停用 PATCH B 先提交；A 随后写回。
// 最终必须仍停用——改名请求没有显式要求重启用，过期快照不得复活任务。
func TestPatchRenameDoesNotResurrectConcurrentDisable(t *testing.T) {
	f := newM4Fixture(t)
	created := newPatchFixtureSchedule(t, f)

	barrier := newPatchBarrier()
	f.server.scheduleEditBarrier = barrier.hook

	done := make(chan *int, 1)
	go func() {
		rec := jsonRequest(f.server, http.MethodPatch, "/api/v1/schedules/"+created.ID, `{"name":"改名后"}`)
		code := rec.Code
		done <- &code
	}()
	<-barrier.entered // A 已停在读写之间

	// B：完整提交停用。
	recB := jsonRequest(f.server, http.MethodPatch, "/api/v1/schedules/"+created.ID, `{"enabled":false}`)
	if recB.Code != http.StatusOK {
		t.Fatalf("B 停用失败: %d %s", recB.Code, recB.Body.String())
	}

	close(barrier.release)
	codeA := <-done
	if codeA == nil || *codeA != http.StatusOK {
		t.Fatalf("A 改名重试未成功: %v", codeA)
	}

	final, err := f.store.GetSchedule(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("读取最终状态失败: %v", err)
	}
	if final.Enabled {
		t.Fatalf("改名 PATCH 复活了并发停用: enabled=%v", final.Enabled)
	}
	if final.Name != "改名后" {
		t.Fatalf("A 的改名未落库: %s", final.Name)
	}
}

// 缺陷②：改名请求 A 与改频 PATCH B 交错。A 的重试不得用旧快照的 cron/next
// 覆盖 B；最终保留 B 的新 Cron 与 next_run_at，A 只落自己的改名。
func TestPatchRenameKeepsConcurrentCronChange(t *testing.T) {
	f := newM4Fixture(t)
	created := newPatchFixtureSchedule(t, f)

	barrier := newPatchBarrier()
	f.server.scheduleEditBarrier = barrier.hook

	done := make(chan *int, 1)
	go func() {
		rec := jsonRequest(f.server, http.MethodPatch, "/api/v1/schedules/"+created.ID, `{"name":"改名后"}`)
		code := rec.Code
		done <- &code
	}()
	<-barrier.entered // A 已停在读写之间

	// B：完整提交改频（服务端会按新 Cron 重排 next_run_at）。
	recB := jsonRequest(f.server, http.MethodPatch, "/api/v1/schedules/"+created.ID, `{"cron":"0 10 * * *"}`)
	if recB.Code != http.StatusOK {
		t.Fatalf("B 改频失败: %d %s", recB.Code, recB.Body.String())
	}
	bBody := decodeBody[store.Schedule](t, recB)

	close(barrier.release)
	codeA := <-done
	if codeA == nil || *codeA != http.StatusOK {
		t.Fatalf("A 改名重试未成功: %v", codeA)
	}

	final, err := f.store.GetSchedule(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("读取最终状态失败: %v", err)
	}
	if final.Cron != "0 10 * * *" {
		t.Fatalf("A 的重放覆盖了 B 的新 Cron: %s", final.Cron)
	}
	if !final.NextRunAt.Equal(bBody.NextRunAt) {
		t.Fatalf("next_run_at 被 A 覆盖: got=%s want=%s", final.NextRunAt, bBody.NextRunAt)
	}
	if final.Name != "改名后" {
		t.Fatalf("A 的改名未落库: %s", final.Name)
	}
}
