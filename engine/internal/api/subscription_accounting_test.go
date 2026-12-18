package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"ipcheck/engine/internal/nodeconfig"
	"ipcheck/engine/internal/store"
	"ipcheck/engine/internal/subscription"
)

// 源条目账目 e2e（设计 §6）：sourceCount = imported + duplicated + skipped。
// 导入路径：新订阅库空，完整条目全部新增；刷新路径：相同内容再次拉取时，
// 完整条目全部命中库中已有配置 → 存储侧重复，imported 归零但账目仍封闭。
func TestImportAndRefreshSourceAccounting(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, nil)

	// 第一次：URL 导入。/ok 返回 2 个有效节点（ss + trojan）+ 1 行畸形内容。
	body, _ := json.Marshal(map[string]string{"kind": "url", "name": "账目订阅", "url": fixture.URL + "/ok"})
	created := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if created.Code != http.StatusCreated {
		t.Fatalf("导入应返回 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var first struct {
		Imported         int            `json:"imported"`
		Duplicated       int            `json:"duplicated"`
		SourceCount      int            `json:"sourceCount"`
		Skipped          int            `json:"skipped"`
		ParsedDuplicates int            `json:"parsedDuplicates"`
		StoredDuplicates int            `json:"storedDuplicates"`
		SourceKinds      map[string]int `json:"sourceKinds"`
		ParsedKinds      map[string]int `json:"parsedKinds"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &first); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	if first.Imported != 2 || first.Duplicated != 0 || first.SourceCount != 3 || first.Skipped != 1 {
		t.Fatalf("导入账目应为 源3=导入2+跳过1，实际: %+v", first)
	}
	if first.ParsedDuplicates != 0 || first.StoredDuplicates != 0 {
		t.Fatalf("首次导入不应有重复: %+v", first)
	}
	// parsedKinds 语义不变（只算解析成功节点）；sourceKinds 同内容（畸形行无协议）。
	if first.ParsedKinds["ss"] != 1 || first.ParsedKinds["trojan"] != 1 {
		t.Fatalf("parsedKinds 语义应保持: %+v", first.ParsedKinds)
	}
	if first.SourceKinds["ss"] != 1 || first.SourceKinds["trojan"] != 1 || len(first.SourceKinds) != 2 {
		t.Fatalf("sourceKinds 不正确: %+v", first.SourceKinds)
	}

	var sub struct {
		Subscription struct {
			ID string `json:"id"`
		} `json:"subscription"`
	}
	_ = json.Unmarshal(created.Body.Bytes(), &sub)

	// 第二次：刷新同一地址，内容完全相同 → 完整条目全部与库中已有配置相同。
	refresh := doJSON(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", testToken, "")
	if refresh.Code != http.StatusOK {
		t.Fatalf("刷新应返回 200，实际 %d：%s", refresh.Code, refresh.Body.String())
	}
	var second struct {
		Imported         int            `json:"imported"`
		Duplicated       int            `json:"duplicated"`
		Removed          int            `json:"removed"`
		SourceCount      int            `json:"sourceCount"`
		Skipped          int            `json:"skipped"`
		ParsedDuplicates int            `json:"parsedDuplicates"`
		StoredDuplicates int            `json:"storedDuplicates"`
		SourceKinds      map[string]int `json:"sourceKinds"`
		ParsedKinds      map[string]int `json:"parsedKinds"`
	}
	if err := json.Unmarshal(refresh.Body.Bytes(), &second); err != nil {
		t.Fatalf("解析刷新响应失败: %v", err)
	}
	if second.Imported != 0 || second.StoredDuplicates != 2 || second.Duplicated != 2 {
		t.Fatalf("刷新账目应为 导入0+存储重复2，实际: %+v", second)
	}
	if second.SourceCount != 3 || second.Skipped != 1 || second.ParsedDuplicates != 0 {
		t.Fatalf("刷新解析侧账目不正确: %+v", second)
	}
	if second.Removed != 0 {
		t.Fatalf("内容未变不应有下线节点: %+v", second)
	}
	// 恒等式：sourceCount = imported + duplicated + skipped。
	if second.Imported+second.Duplicated+second.Skipped != second.SourceCount {
		t.Fatalf("刷新账目不封闭: %+v", second)
	}
	if second.ParsedKinds["ss"] != 1 || second.ParsedKinds["trojan"] != 1 {
		t.Fatalf("刷新 parsedKinds 语义应保持: %+v", second.ParsedKinds)
	}
}

// 解析重复与存储重复分列：同一份内容里同参数条目出现三次时，
// duplicated 全部来自解析重复（parsedDuplicates），存储侧为 0（新订阅库空）。
func TestImportSourceAccountingSeparatesParsedAndStoredDuplicates(t *testing.T) {
	server := newStoreServer(t, nil)
	// /ok 内容导入两次到不同订阅：第一次导入 2 个完整节点；
	// 第二次导入到新订阅——库中已有的是另一个订阅的节点，跨订阅不算
	// 存储重复（fingerprint 冲突按订阅隔离），parsedDuplicates 才是同一份
	// 内容里的重复。这里用同一订阅的 refresh 前先改订阅内容不可行（url 固定），
	// 因此本用例验证：含解析重复的内容导入时 duplicated = parsedDuplicates。
	paste := strings.Join([]string{
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:dup-pass")) + "@d.example.com:8388#DUP",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:dup-pass")) + "@d.example.com:8388#DUP",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:dup-pass")) + "@d.example.com:8388#DUP",
	}, "\n")
	body, _ := json.Marshal(map[string]string{"kind": "paste", "name": "重复账目", "content": paste})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("导入应返回 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Imported         int `json:"imported"`
		Duplicated       int `json:"duplicated"`
		SourceCount      int `json:"sourceCount"`
		Skipped          int `json:"skipped"`
		ParsedDuplicates int `json:"parsedDuplicates"`
		StoredDuplicates int `json:"storedDuplicates"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if payload.Imported != 1 || payload.ParsedDuplicates != 2 || payload.Duplicated != 2 || payload.StoredDuplicates != 0 {
		t.Fatalf("三条相同条目应为 导入1+解析重复2，实际: %+v", payload)
	}
	if payload.SourceCount != 3 || payload.Skipped != 0 {
		t.Fatalf("源条目应为 3、无跳过: %+v", payload)
	}
	if payload.Imported+payload.Duplicated+payload.Skipped != payload.SourceCount {
		t.Fatalf("账目不封闭: %+v", payload)
	}
}

// 账目对比降级（Qoder 返工 finding 6）：读取库中已有修订失败时绝不静默把
// 所有完整条目冒充成真实新增——导入行为不变（完整条目仍全部送存储），
// 但 ComparisonDegraded（响应 accountingDegraded=true）显式标记，完整条目
// 全部按新增计，sourceCount 恒等式继续成立。store 不在本任务 allowed_paths
// 内、无法注入故障，因此在账目合成边界（accountingWithComparison）以
// compareErr 模拟「读库失败」，并用同一输入的读取成功路径做对照。
func TestAccountingWithComparisonDegradedMarksUntrustedImportedCounts(t *testing.T) {
	newNode := func(host string) subscription.Node {
		uri := "ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:deg-pass")) + "@" + host + ":8388#D"
		node, err := subscription.ParseURI(uri)
		if err != nil {
			t.Fatalf("合成节点解析失败: %v", err)
		}
		if node.Config == nil {
			t.Fatalf("合成节点应有规范配置")
		}
		return node
	}
	nodes := []subscription.Node{newNode("d1.example.com"), newNode("d2.example.com")}
	stats := subscription.PayloadStats{
		SourceCount: 3, Complete: 2, Failed: 1,
		SourceKinds: map[string]int{"ss": 3},
	}

	degraded := accountingWithComparison(nodes, stats, nil, errors.New("db unavailable"))
	if !degraded.ComparisonDegraded {
		t.Fatalf("读库失败必须显式降级: %+v", degraded)
	}
	if degraded.Imported != 2 || degraded.StoredDuplicates != 0 || degraded.Duplicated != 0 || degraded.Skipped != 1 {
		t.Fatalf("降级口径应为完整条目全部按新增计: %+v", degraded)
	}
	if degraded.Imported+degraded.Duplicated+degraded.Skipped != degraded.SourceCount {
		t.Fatalf("降级时账目仍应封闭: %+v", degraded)
	}

	revisions := map[string]store.NodeConfigRevision{}
	for _, node := range nodes {
		revision, err := node.Config.Clone().Identity()
		if err != nil || revision == "" {
			t.Fatalf("合成节点应能算出修订: %v", err)
		}
		revisions[revision] = store.NodeConfigRevision{Revision: revision, State: store.ConfigStateCanonical}
	}
	normal := accountingWithComparison(nodes, stats, revisions, nil)
	if normal.ComparisonDegraded {
		t.Fatalf("读取成功不应降级: %+v", normal)
	}
	if normal.Imported != 0 || normal.StoredDuplicates != 2 || normal.Duplicated != 2 {
		t.Fatalf("同内容刷新应为 存储重复2+导入0: %+v", normal)
	}
	if normal.Imported+normal.Duplicated+normal.Skipped != normal.SourceCount {
		t.Fatalf("正常路径账目应封闭: %+v", normal)
	}
}

// 配置标识失败兜底（Qoder 返工 finding 7）：完整条目的 Config.Identity
// 失败时不能计入 imported（不能冒充新增），也不参与存储重复判定；归入
// skipped 保持 sourceCount = imported + duplicated + skipped 封闭。
// 该分支实际不可达：Config 只在规范解析 + Normalize 全部成功后挂载，
// Identity 是同一内容的 Clone+Normalize+序列化确定性哈希——但不变量兜底
// 必须可判定，这里用合成的非法版本配置强制触发验证。
func TestAccountingIdentityFailureCountsAsSkippedNotImported(t *testing.T) {
	good, err := subscription.ParseURI(
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:idf-pass")) + "@g.example.com:8388#G")
	if err != nil {
		t.Fatalf("合成节点解析失败: %v", err)
	}
	if good.Config == nil {
		t.Fatalf("合成节点应有规范配置")
	}
	badIdentity := &nodeconfig.RuntimeConfig{Version: 999, Protocol: nodeconfig.ProtocolShadowsocks}
	if _, identityErr := badIdentity.Clone().Identity(); identityErr == nil {
		t.Fatalf("夹具应能触发 Identity 失败")
	}
	nodes := []subscription.Node{
		{Protocol: "ss", Config: good.Config},
		{Protocol: "ss", Config: badIdentity},
	}
	stats := subscription.PayloadStats{
		SourceCount: 2, Complete: 2,
		SourceKinds: map[string]int{"ss": 2},
	}

	accounting := accountingWithComparison(nodes, stats, nil, nil)
	if accounting.ComparisonDegraded {
		t.Fatalf("标识失败不是读库降级，不应标记 degraded: %+v", accounting)
	}
	if accounting.Imported != 1 {
		t.Fatalf("只有可计算标识的条目算新增: %+v", accounting)
	}
	if accounting.StoredDuplicates != 0 || accounting.Duplicated != 0 {
		t.Fatalf("标识失败的条目不得算存储重复: %+v", accounting)
	}
	if accounting.Skipped != 1 {
		t.Fatalf("标识失败的条目应归入 skipped 保持账目闭合: %+v", accounting)
	}
	if accounting.Imported+accounting.Duplicated+accounting.Skipped != accounting.SourceCount {
		t.Fatalf("账目不封闭: %+v", accounting)
	}
}
