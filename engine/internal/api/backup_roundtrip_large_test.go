package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/backup"
	"ipcheck/engine/internal/store"
)

func TestSavedBackupRestoresWithTenThousandNodes(t *testing.T) {
	const nodeCount = 10_000
	ctx := context.Background()
	st := openSettingsStore(t)
	server := newSettingsServer(t, st)
	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "日本测试订阅", Kind: "paste", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	nodes := make([]store.NodeRecord, nodeCount)
	for i := range nodes {
		nodes[i] = store.NodeRecord{
			Name: fmt.Sprintf("日本备用节点 %05d", i), Protocol: "ss", Host: "127.0.0.1",
			Port: 20_000 + i, Fingerprint: fmt.Sprintf("backup-node-%05d", i),
		}
	}
	if added, _, err := st.ReplaceNodes(ctx, sub.ID, nodes); err != nil || added != nodeCount {
		t.Fatalf("seed %d nodes: added=%d err=%v", nodeCount, added, err)
	}
	schedule, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "每日检查", Cron: "0 9 * * *", Enabled: true, Scope: store.ScopeAllNodes,
		CheckItems: []string{store.ItemAI}, NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	saved := jsonRequest(server, http.MethodPost, "/api/v1/backup/save", "")
	if saved.Code != http.StatusCreated {
		t.Fatalf("save backup: HTTP %d", saved.Code)
	}
	file := decodeBody[struct{ Path string }](t, saved)
	body, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= 1<<20 {
		t.Fatalf("expected a backup larger than 1 MiB, got %d bytes", len(body))
	}
	t.Logf("saved backup: %d nodes, %d bytes", nodeCount, len(body))
	if err := st.DeleteSchedule(ctx, schedule.ID); err != nil {
		t.Fatal(err)
	}
	restored := jsonRequest(server, http.MethodPost, "/api/v1/backup/restore", string(body))
	if restored.Code != http.StatusOK {
		t.Fatalf("restore app-generated backup: HTTP %d, code %s", restored.Code, decodeError(t, restored).Error.Code)
	}
	result := decodeBody[struct{ Result backup.Result }](t, restored).Result
	if !result.SettingsApplied || result.SchedulesRestored != 1 {
		t.Fatalf("restore result: %+v", result)
	}
	schedules, err := st.ListSchedules(ctx)
	if err != nil || len(schedules) != 1 || schedules[0].Name != schedule.Name || schedules[0].Cron != schedule.Cron {
		t.Fatalf("restored schedules: %+v, err=%v", schedules, err)
	}
	if count, err := st.CountNodes(ctx); err != nil || count != nodeCount {
		t.Fatalf("restore must preserve existing nodes: count=%d err=%v", count, err)
	}
}

func TestRestoreBackupRejectsInvalidDocumentsWithoutApplying(t *testing.T) {
	st := openSettingsStore(t)
	server := newSettingsServer(t, st)
	generated := doRequest(server, http.MethodGet, "/api/v1/backup", "127.0.0.1:8787", testToken)
	if generated.Code != http.StatusOK {
		t.Fatalf("get backup: HTTP %d", generated.Code)
	}
	valid := generated.Body.String()
	ctx := context.Background()
	schedule, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "原有任务", Cron: "0 9 * * *", Enabled: true, Scope: store.ScopeAllNodes,
		CheckItems: []string{store.ItemAI}, NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name   string
		suffix string
		status int
		code   string
	}{
		{"extra document", "{}", http.StatusBadRequest, "INVALID_BODY"},
		{"oversized document", strings.Repeat(" ", 16<<20), http.StatusRequestEntityTooLarge, "TOO_LARGE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			restored := jsonRequest(server, http.MethodPost, "/api/v1/backup/restore", valid+test.suffix)
			if restored.Code != test.status {
				t.Errorf("restore status: got %d, want %d", restored.Code, test.status)
			} else if code := decodeError(t, restored).Error.Code; code != test.code {
				t.Errorf("restore code: got %s, want %s", code, test.code)
			}
			if _, err := st.GetSchedule(ctx, schedule.ID); err != nil {
				t.Fatalf("rejected restore must preserve the existing schedule: %v", err)
			}
		})
	}
}
