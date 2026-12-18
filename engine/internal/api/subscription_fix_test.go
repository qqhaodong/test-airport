package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"ipcheck/engine/internal/store"
)

// 问题 01、04、05 的修复验证测试（使用合成夹具，不访问真实订阅源）

// testSource 是记录请求 URL 的合成订阅源（用于验证刷新时使用真实令牌）
type testSource struct {
	server   *httptest.Server
	mu       sync.Mutex
	requests []string
}

func newTestSource(t *testing.T) *testSource {
	t.Helper()
	source := &testSource{requests: make([]string, 0)}
	source.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source.mu.Lock()
		source.requests = append(source.requests, r.URL.String())
		source.mu.Unlock()
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ss://YWVzLTI1Ni1nY206c3ludGhldGljLXBhc3NAMTI3LjAuMC4xOjE4MzAx#Test-Node"))
	}))
	t.Cleanup(source.server.Close)
	return source
}

func (s *testSource) wasRequestedWithToken(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, req := range s.requests {
		if strings.Contains(req, "token="+token) {
			return true
		}
	}
	return false
}

// TestIssue01_EditDialogDoesNotWriteBackSanitizedMask 验证问题 01 的修复：
// 编辑订阅时，不能把响应中的脱敏地址写回数据库。
// 前端和后端都应该拒绝包含 *** 的地址。
func TestIssue01_EditDialogDoesNotWriteBackSanitizedMask(t *testing.T) {
	source := newTestSource(t)
	server := newStoreServer(t, nil)

	// 1. 导入一个带 token 的订阅（使用测试源地址 + 查询参数）
	testURL := source.server.URL + "?token=real-secret-token&region=hk"
	importBody := `{
		"kind": "url",
		"name": "Test Subscription",
		"url": "` + testURL + `"
	}`
	importResp := postJSON(server, "/api/v1/subscriptions", importBody, testToken)
	if importResp.Code != http.StatusCreated {
		t.Fatalf("导入失败：%d - %s", importResp.Code, importResp.Body.String())
	}
	var importResult importResponse
	if err := json.Unmarshal(importResp.Body.Bytes(), &importResult); err != nil {
		t.Fatal(err)
	}
	subID := importResult.Subscription.ID

	// 2. 验证响应中的 URL 已脱敏
	if !strings.Contains(importResult.Subscription.URL, "/***") || strings.Contains(importResult.Subscription.URL, "?") {
		t.Fatalf("导入响应应该隐藏路径和查询串，实际：%s", importResult.Subscription.URL)
	}
	if strings.Contains(importResult.Subscription.URL, "real-secret-token") {
		t.Fatal("导入响应不应泄露真实令牌")
	}

	// 3. 验证数据库保留了原始地址
	dbSub, err := server.store.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dbSub.URL, "token=real-secret-token") {
		t.Fatalf("数据库应保留真实令牌用于刷新，实际：%s", dbSub.URL)
	}

	// 4. 尝试把展示地址写回。
	sanitizedURL := importResult.Subscription.URL
	editBody := `{
		"name": "Updated Name",
		"url": "` + sanitizedURL + `"
	}`
	editResp := doJSON(server, "PATCH", "/api/v1/subscriptions/"+subID, testToken, editBody)

	// 后端应该拒绝包含 *** 的地址
	if editResp.Code == http.StatusOK {
		t.Fatalf("编辑带掩码的地址应该失败，实际成功：%s", editResp.Body.String())
	}
	respBody := editResp.Body.String()
	if !strings.Contains(respBody, "脱敏") && !strings.Contains(respBody, "***") && !strings.Contains(respBody, "编码形式") {
		t.Fatalf("错误消息应提及脱敏占位符或编码形式，实际：%s", respBody)
	}

	// 5. 验证数据库中的地址未被破坏
	dbSubAfterBadEdit, err := server.store.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dbSubAfterBadEdit.URL, "token=real-secret-token") {
		t.Fatalf("失败的编辑不应改变数据库中的地址，实际：%s", dbSubAfterBadEdit.URL)
	}

	// 6. 测试 URL 编码的掩码也被拒绝
	encodedMaskURL := strings.ReplaceAll(testURL, "real-secret-token", "%2A%2A%2A")
	editEncodedBody := `{
		"name": "Try Encoded Mask",
		"url": "` + encodedMaskURL + `"
	}`
	editEncodedResp := doJSON(server, "PATCH", "/api/v1/subscriptions/"+subID, testToken, editEncodedBody)
	if editEncodedResp.Code == http.StatusOK {
		t.Fatal("编辑带 URL 编码掩码的地址应该失败")
	}

	// 7. 只改名称（不发送 url 字段）应该成功
	editNameOnlyBody := `{"name": "Name Changed"}`
	editNameResp := doJSON(server, "PATCH", "/api/v1/subscriptions/"+subID, testToken, editNameOnlyBody)
	if editNameResp.Code != http.StatusOK {
		t.Fatalf("只改名称应该成功，实际：%d - %s", editNameResp.Code, editNameResp.Body.String())
	}

	// 8. 验证名称已更新但地址保持不变
	dbSubAfterNameEdit, err := server.store.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}
	if dbSubAfterNameEdit.Name != "Name Changed" {
		t.Fatalf("名称应该已更新，实际：%s", dbSubAfterNameEdit.Name)
	}
	if !strings.Contains(dbSubAfterNameEdit.URL, "token=real-secret-token") {
		t.Fatalf("只改名称不应改变地址，实际：%s", dbSubAfterNameEdit.URL)
	}

	// 9. 验证刷新仍然使用原始地址
	refreshResp := postJSON(server, "/api/v1/subscriptions/"+subID+"/refresh", `{}`, testToken)
	if refreshResp.Code != http.StatusOK {
		t.Fatalf("刷新应该成功（使用数据库中的原始令牌），实际：%d - %s", refreshResp.Code, refreshResp.Body.String())
	}
	if !source.wasRequestedWithToken("real-secret-token") {
		t.Fatal("刷新应该使用真实令牌请求上游，而不是掩码")
	}

	// 10. 显式替换为完整新地址应该成功
	newTestURL := source.server.URL + "?token=new-token-123&region=us"
	replaceBody := `{
		"name": "With New Token",
		"url": "` + newTestURL + `"
	}`
	replaceResp := doJSON(server, "PATCH", "/api/v1/subscriptions/"+subID, testToken, replaceBody)
	if replaceResp.Code != http.StatusOK {
		t.Fatalf("显式替换完整地址应该成功，实际：%d - %s", replaceResp.Code, replaceResp.Body.String())
	}

	// 11. 验证地址已替换
	dbSubAfterReplace, err := server.store.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dbSubAfterReplace.URL, "token=new-token-123") {
		t.Fatalf("地址应该已替换为新 token，实际：%s", dbSubAfterReplace.URL)
	}

	// 12. 验证刷新使用新地址
	source.requests = nil // 清空请求历史
	refreshResp2 := postJSON(server, "/api/v1/subscriptions/"+subID+"/refresh", `{}`, testToken)
	if refreshResp2.Code != http.StatusOK {
		t.Fatalf("使用新地址刷新应该成功，实际：%d - %s", refreshResp2.Code, refreshResp2.Body.String())
	}
	if !source.wasRequestedWithToken("new-token-123") {
		t.Fatal("刷新应该使用新替换的令牌")
	}
}

// TestIssue04_UpdateSubscriptionAndProfileAreTransactional 验证问题 04 的修复：
// 订阅本体字段与请求配置必须在同一个事务中提交。
func TestIssue04_UpdateSubscriptionAndProfileAreTransactional(t *testing.T) {
	source := newTestSource(t)
	server := newStoreServer(t, nil)

	// 1. 导入一个订阅
	importBody := `{
		"kind": "url",
		"name": "Original Subscription",
		"url": "` + source.server.URL + `",
		"networkMode": "system",
		"requestProfile": "clash"
	}`
	importResp := postJSON(server, "/api/v1/subscriptions", importBody, testToken)
	if importResp.Code != http.StatusCreated {
		t.Fatalf("导入失败：%d - %s", importResp.Code, importResp.Body.String())
	}
	var importResult importResponse
	if err := json.Unmarshal(importResp.Body.Bytes(), &importResult); err != nil {
		t.Fatal(err)
	}
	subID := importResult.Subscription.ID

	// 2. 验证初始请求配置
	initialProfile, err := server.loadSubscriptionProfile(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}
	if string(initialProfile.NetworkMode) != "system" || string(initialProfile.Profile) != "clash" {
		t.Fatalf("初始请求配置不正确：%+v", initialProfile)
	}

	// 3. 同时修改订阅名称和请求配置
	updateBody := `{
		"name": "Updated Name",
		"networkMode": "direct",
		"requestProfile": "custom",
		"customUA": "TestUA/1.0"
	}`
	updateResp := doJSON(server, "PATCH", "/api/v1/subscriptions/"+subID, testToken, updateBody)
	if updateResp.Code != http.StatusOK {
		t.Fatalf("更新失败：%d - %s", updateResp.Code, updateResp.Body.String())
	}

	// 4. 验证订阅本体和请求配置都已更新
	updatedSub, err := server.store.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedSub.Name != "Updated Name" {
		t.Fatalf("订阅名称应该已更新，实际：%s", updatedSub.Name)
	}

	updatedProfile, err := server.loadSubscriptionProfile(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}
	if string(updatedProfile.NetworkMode) != "direct" {
		t.Fatalf("NetworkMode 应该已更新为 direct，实际：%s", updatedProfile.NetworkMode)
	}
	if string(updatedProfile.Profile) != "custom" {
		t.Fatalf("RequestProfile 应该已更新为 custom，实际：%s", updatedProfile.Profile)
	}
	if updatedProfile.CustomUA != "TestUA/1.0" {
		t.Fatalf("CustomUA 应该已更新为 TestUA/1.0，实际：%s", updatedProfile.CustomUA)
	}

	// 注意：完整的故障注入测试（让第二步写入失败，验证第一步回滚）需要
	// 测试专用的 Store 钩子或模拟，当前测试验证正常流程的原子性。
}

// TestIssue04_UpdateSubscriptionWithSettingsRollback 验证问题 04 修复中的事务回滚：
// 当 settings 写入失败时，订阅本体也应该回滚。
func TestIssue04_UpdateSubscriptionWithSettingsRollback(t *testing.T) {
	source := newTestSource(t)
	server := newStoreServer(t, nil)

	// 1. 导入一个订阅并设置初始请求配置
	importBody := `{
		"kind": "url",
		"name": "Subscription for Rollback Test",
		"url": "` + source.server.URL + `",
		"networkMode": "system",
		"requestProfile": "clash"
	}`
	importResp := postJSON(server, "/api/v1/subscriptions", importBody, testToken)
	if importResp.Code != http.StatusCreated {
		t.Fatalf("导入失败：%d - %s", importResp.Code, importResp.Body.String())
	}
	var importResult importResponse
	if err := json.Unmarshal(importResp.Body.Bytes(), &importResult); err != nil {
		t.Fatal(err)
	}
	subID := importResult.Subscription.ID

	// 保存导入后的原始值
	originalName := importResult.Subscription.Name
	originalCron := importResult.Subscription.UpdateCron
	profileKey := subscriptionProfileKey(subID)
	originalProfile, err := server.store.GetSetting(context.Background(), profileKey)
	if err != nil && !errors.Is(err, store.ErrSettingNotFound) {
		t.Fatal(err)
	}

	// 2. 验证原始 profile 存在
	if originalProfile == "" {
		t.Fatal("profile 应该已保存")
	}

	// 3. 在数据库上安装 trigger 拒绝 settings 表的写入
	// 通过 database/sql 连接到同一个 SQLite 文件
	dbPath := server.store.Path()
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("打开数据库文件失败：%v", err)
	}
	defer sqlDB.Close()

	// 安装两个 trigger：BEFORE INSERT 和 BEFORE UPDATE，都拒绝当前 profileKey 的写入
	triggerInsertSQL := `
		CREATE TRIGGER IF NOT EXISTS trigger_reject_settings_insert_` + strings.ReplaceAll(subID, "-", "_") + `
		BEFORE INSERT ON settings
		WHEN NEW.key = '` + profileKey + `'
		BEGIN
			SELECT RAISE(ABORT, 'injected profile write failure');
		END;
	`
	triggerUpdateSQL := `
		CREATE TRIGGER IF NOT EXISTS trigger_reject_settings_update_` + strings.ReplaceAll(subID, "-", "_") + `
		BEFORE UPDATE ON settings
		WHEN NEW.key = '` + profileKey + `'
		BEGIN
			SELECT RAISE(ABORT, 'injected profile write failure');
		END;
	`

	if _, err := sqlDB.ExecContext(context.Background(), triggerInsertSQL); err != nil {
		t.Fatalf("安装 INSERT trigger 失败：%v", err)
	}
	if _, err := sqlDB.ExecContext(context.Background(), triggerUpdateSQL); err != nil {
		t.Fatalf("安装 UPDATE trigger 失败：%v", err)
	}

	// 验证 trigger 已安装
	var triggerCount int
	err = sqlDB.QueryRowContext(
		context.Background(),
		`SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name LIKE 'trigger_reject_settings_%' || ?`,
		strings.ReplaceAll(subID, "-", "_"),
	).Scan(&triggerCount)
	if err != nil {
		t.Fatalf("查询 trigger 失败：%v", err)
	}
	if triggerCount < 2 {
		t.Fatalf("trigger 安装失败：期望 2 个，实际 %d 个", triggerCount)
	}
	t.Logf("确认已安装 %d 个 trigger", triggerCount)

	defer func() {
		// 清理 trigger
		triggerDropInsert := `DROP TRIGGER IF EXISTS trigger_reject_settings_insert_` + strings.ReplaceAll(subID, "-", "_")
		triggerDropUpdate := `DROP TRIGGER IF EXISTS trigger_reject_settings_update_` + strings.ReplaceAll(subID, "-", "_")
		if _, err := sqlDB.ExecContext(context.Background(), triggerDropInsert); err != nil {
			t.Logf("清理 INSERT trigger 失败：%v", err)
		}
		if _, err := sqlDB.ExecContext(context.Background(), triggerDropUpdate); err != nil {
			t.Logf("清理 UPDATE trigger 失败：%v", err)
		}
	}()

	// 4. 尝试用 UpdateSubscriptionWithSettings 同时更新名称、Cron 和 请求配置
	// trigger 会阻止 settings 写入，导致整个事务失败
	updateBody := `{
		"name": "Updated Name for Rollback",
		"updateCron": "0 10 * * *",
		"networkMode": "direct",
		"requestProfile": "custom",
		"customUA": "RollbackTest/1.0"
	}`
	updateResp := doJSON(server, "PATCH", "/api/v1/subscriptions/"+subID, testToken, updateBody)

	// 5. 更新应该失败（因为 trigger 拒绝了 settings 写入）
	if updateResp.Code == http.StatusOK {
		t.Fatalf("trigger 拦截的更新应该失败，实际成功")
	}
	if updateResp.Code < 400 {
		t.Fatalf("期望错误码 >= 400，实际：%d", updateResp.Code)
	}

	respBody := updateResp.Body.String()

	// 6. 检查 API 错误响应中是否包含 trigger 证据
	hasAPIEvidence := strings.Contains(respBody, "injected profile write failure") ||
		strings.Contains(respBody, "ABORT") ||
		strings.Contains(respBody, "constraint")

	// 如果 API 隐藏了错误，直接调用 Store 方法进行补充验证
	if !hasAPIEvidence {
		t.Logf("API 响应未暴露 trigger 错误，直接调用 Store 方法验证")

		// 直接调用 store.UpdateSubscriptionWithSettings，应该失败且返回 trigger 错误
		// 构造必要的指针参数
		directName := "Direct Store Test Name"
		originalURL := originalProfile
		enabled := true
		cron := "0 10 * * *"
		autoCheck := false

		settingsUpdates := map[string]string{
			profileKey: `{"networkMode":"direct","requestProfile":"custom","customUA":"RollbackTest/1.0"}`,
		}
		_, storeErr := server.store.UpdateSubscriptionWithSettings(
			context.Background(),
			subID,
			&directName,
			&originalURL,
			&enabled,
			&cron,
			&autoCheck,
			settingsUpdates,
		)

		// 验证 Store 方法返回的错误包含 trigger 证据
		if storeErr == nil {
			t.Fatal("Store.UpdateSubscriptionWithSettings 应该失败（trigger 拦截），实际成功")
		}

		hasStoreEvidence := strings.Contains(storeErr.Error(), "injected profile write failure") ||
			strings.Contains(storeErr.Error(), "ABORT") ||
			strings.Contains(storeErr.Error(), "constraint")

		if !hasStoreEvidence {
			t.Fatalf("Store 错误缺乏 trigger 证据：%v", storeErr)
		}

		t.Logf("Store 方法错误确认 trigger：%v", storeErr)
	} else {
		t.Logf("API 响应包含 trigger 证据")
	}

	// 7. 验证事务完全回滚：所有字段都应该保持原值
	currentSub, err := server.store.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatal(err)
	}

	// 验证名称未被修改
	if currentSub.Name != originalName {
		t.Fatalf("失败事务应该回滚名称，原值：%s，实际：%s", originalName, currentSub.Name)
	}

	// 验证 Cron 未被修改
	if currentSub.UpdateCron != originalCron {
		t.Fatalf("失败事务应该回滚 Cron，原值：%s，实际：%s", originalCron, currentSub.UpdateCron)
	}

	// 验证 profile 未被修改
	currentProfile, err := server.store.GetSetting(context.Background(), profileKey)
	if err != nil && !errors.Is(err, store.ErrSettingNotFound) {
		t.Fatal(err)
	}

	if currentProfile != originalProfile {
		t.Fatalf("失败事务应该回滚 profile，原值长度：%d，实际长度：%d", len(originalProfile), len(currentProfile))
	}

	t.Logf("事务回滚验证通过：name=%s，cron=%s，profile 长度=%d", currentSub.Name, currentSub.UpdateCron, len(currentProfile))
}

// TestIssue05_DeleteSubscriptionCleansUpProfile 验证问题 05 的修复：
// 删除订阅时必须清理其私有的请求配置（subscription_profile:<id>）。
func TestIssue05_DeleteSubscriptionCleansUpProfile(t *testing.T) {
	source := newTestSource(t)
	server := newStoreServer(t, nil)

	// 1. 导入一个订阅并保存自定义请求配置
	importBody := `{
		"kind": "url",
		"name": "Subscription with Custom UA",
		"url": "` + source.server.URL + `",
		"networkMode": "direct",
		"requestProfile": "custom",
		"customUA": "MyCustomUA/9.9"
	}`
	importResp := postJSON(server, "/api/v1/subscriptions", importBody, testToken)
	if importResp.Code != http.StatusCreated {
		t.Fatalf("导入失败：%d - %s", importResp.Code, importResp.Body.String())
	}
	var importResult importResponse
	if err := json.Unmarshal(importResp.Body.Bytes(), &importResult); err != nil {
		t.Fatal(err)
	}
	subID := importResult.Subscription.ID

	// 2. 验证请求配置已保存
	profileKey := subscriptionProfileKey(subID)
	savedProfile, err := server.store.GetSetting(context.Background(), profileKey)
	if err != nil {
		t.Fatalf("请求配置应该已保存，实际错误：%v", err)
	}
	if !strings.Contains(savedProfile, "MyCustomUA") {
		t.Fatalf("保存的请求配置应该包含自定义 UA，实际：%s", savedProfile)
	}

	// 3. 验证订阅的节点也已创建
	nodesBefore, err := server.store.ListNodes(context.Background(), store.NodeFilter{SubscriptionID: subID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(nodesBefore) == 0 {
		t.Fatal("导入应该创建至少一个节点")
	}

	// 4. 删除订阅
	deleteResp := doJSON(server, "DELETE", "/api/v1/subscriptions/"+subID, testToken, "")
	if deleteResp.Code != http.StatusNoContent {
		t.Fatalf("删除应该成功，实际：%d - %s", deleteResp.Code, deleteResp.Body.String())
	}

	// 5. 验证订阅已删除
	_, err = server.store.GetSubscription(context.Background(), subID)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("订阅应该已删除，实际错误：%v", err)
	}

	// 6. 验证节点已级联删除（外键约束）
	nodesAfter, err := server.store.ListNodes(context.Background(), store.NodeFilter{SubscriptionID: subID, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(nodesAfter) != 0 {
		t.Fatalf("节点应该已级联删除，实际还有 %d 个", len(nodesAfter))
	}

	// 7. 验证请求配置也已清理
	_, err = server.store.GetSetting(context.Background(), profileKey)
	if !errors.Is(err, store.ErrSettingNotFound) {
		t.Fatalf("请求配置应该已删除，实际错误：%v", err)
	}
}
