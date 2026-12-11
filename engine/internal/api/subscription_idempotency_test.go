package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"ipcheck/engine/internal/store"
)

func idempotentImportBody(t *testing.T, key, content string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"kind": "paste", "content": content, "clientRequestId": key})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestImportRequestIDReplaysAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db.sqlite")
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, func(o *Options) { o.Store = st })
	body := idempotentImportBody(t, "retry-key", fixtureSubscription())
	first := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, body)
	if first.Code != http.StatusCreated {
		t.Fatalf("首次导入：%d %s", first.Code, first.Body.String())
	}
	var original importResponse
	if err := json.Unmarshal(first.Body.Bytes(), &original); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	server = newTestServer(t, func(o *Options) { o.Store = st })
	retry := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, body)
	if retry.Code != http.StatusCreated {
		t.Fatalf("重启后重试：%d %s", retry.Code, retry.Body.String())
	}
	var replayed importResponse
	if err := json.Unmarshal(retry.Body.Bytes(), &replayed); err != nil {
		t.Fatal(err)
	}
	if original.Subscription.ID == "" || replayed.Subscription.ID != original.Subscription.ID || replayed.Imported != original.Imported {
		t.Fatalf("重放结果不同：%+v / %+v", original, replayed)
	}
	count, err := st.CountSubscriptions(context.Background())
	if err != nil || count != 1 {
		t.Fatalf("应只存在一个订阅：count=%d err=%v", count, err)
	}
	changed := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, idempotentImportBody(t, "retry-key", fixtureSubscription()+"\n# changed"))
	if changed.Code != http.StatusConflict {
		t.Fatalf("同一键不同请求应 409，实际 %d", changed.Code)
	}
	conflict := decodeRawError(t, changed)
	if conflict["code"] != "IMPORT_REQUEST_CONFLICT" || conflict["prdCode"] != "invalid_request" || conflict["advice"] == "" {
		t.Fatalf("冲突响应应有映射和操作建议：%+v", conflict)
	}
}

func TestConcurrentImportSameRequestIDCreatesOneSubscription(t *testing.T) {
	server := newStoreServer(t, nil)
	body := idempotentImportBody(t, "concurrent-key", fixtureSubscription())
	var wg sync.WaitGroup
	responses := make([]int, 2)
	ids := make([]string, 2)
	for i := range responses {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, body)
			responses[i] = r.Code
			var result importResponse
			_ = json.Unmarshal(r.Body.Bytes(), &result)
			ids[i] = result.Subscription.ID
		}(i)
	}
	wg.Wait()
	if responses[0] != http.StatusCreated || responses[1] != http.StatusCreated || ids[0] == "" || ids[0] != ids[1] {
		t.Fatalf("并发请求应重放同一订阅：status=%v ids=%v", responses, ids)
	}
	count, err := server.store.CountSubscriptions(context.Background())
	if err != nil || count != 1 {
		t.Fatalf("应只存在一个订阅：count=%d err=%v", count, err)
	}
}

func TestIdempotentURLImportPreservesResponseAndRequestProfile(t *testing.T) {
	source := newProfileSource(t)
	server := newStoreServer(t, nil)
	makeBody := func(key string) string {
		body := map[string]string{"kind": "url", "name": "兼容订阅", "url": source.server.URL + "/private-path?session=private-session&token=private-token", "networkMode": "direct", "requestProfile": "custom", "customUA": "SyntheticUA/9.9"}
		if key != "" {
			body["clientRequestId"] = key
		}
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	legacy := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, makeBody(""))
	first := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, makeBody("url-key"))
	if legacy.Code != http.StatusCreated || first.Code != http.StatusCreated {
		t.Fatalf("导入失败：legacy=%d %s, keyed=%d %s", legacy.Code, legacy.Body.String(), first.Code, first.Body.String())
	}
	var oldResult, result importResponse
	if err := json.Unmarshal(legacy.Body.Bytes(), &oldResult); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(first.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Imported != oldResult.Imported || result.Imported != 1 || result.Subscription.NodeCount != 1 || len(result.Nodes) != 1 || !reflect.DeepEqual(result.SourceKinds, oldResult.SourceKinds) || !reflect.DeepEqual(result.Issues, oldResult.Issues) {
		t.Fatalf("两条路径的账目或节点不同：legacy=%+v keyed=%+v", oldResult, result)
	}
	if source.lastUA() != "SyntheticUA/9.9" {
		t.Fatalf("导入应使用自定义 UA，实际 %q", source.lastUA())
	}
	profile, err := server.loadSubscriptionProfile(context.Background(), result.Subscription.ID)
	if err != nil || string(profile.NetworkMode) != "direct" || string(profile.Profile) != "custom" || profile.CustomUA != "SyntheticUA/9.9" {
		t.Fatalf("请求配置未正确保存：%+v err=%v", profile, err)
	}
	if strings.Contains(first.Body.String(), "private-token") || strings.Contains(first.Body.String(), "private-session") || strings.Contains(first.Body.String(), "private-path") {
		t.Fatal("响应不能泄露订阅路径、会话或 token")
	}
	var submitted importRequest
	if err := json.Unmarshal([]byte(makeBody("url-key")), &submitted); err != nil {
		t.Fatal(err)
	}
	canonical, err := json.Marshal(submitted)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := server.store.FindSubscriptionImport(context.Background(), "url-key", fmt.Sprintf("%x", sha256.Sum256(canonical)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "private-token") || strings.Contains(string(saved), "private-session") || strings.Contains(string(saved), "private-path") || strings.Contains(string(saved), "synthetic-pass") {
		t.Fatal("持久化的重放响应不能包含订阅 token 或节点凭据")
	}
	// 模拟用户没有收到首次响应：同键重复请求必须获得原响应，且不再请求源站。
	source.server.Close()
	retry := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, makeBody("url-key"))
	if retry.Code != http.StatusCreated || retry.Body.String() != first.Body.String() {
		t.Fatalf("重试应重放完整原响应：%d %s", retry.Code, retry.Body.String())
	}
	count, err := server.store.CountSubscriptions(context.Background())
	if err != nil || count != 2 {
		t.Fatalf("旧路径和新路径应各保留一个订阅：%d %v", count, err)
	}
}
