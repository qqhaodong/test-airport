package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// 导入接口的请求体上限必须与「单份订阅 4 MiB」口径一致。
//
// 回归背景：所有路由共用 decodeJSON 的 1 MiB 截断，1–4 MiB 的本地 YAML / 粘贴内容
// 会被截成半截 JSON，返回 400「请求体不是合法 JSON」——与界面「文件超过 4 MiB 上限」
// 的提示以及本路由自己的 4 MiB 内容校验互相矛盾。

// paddedSubscription 用注释行把合成订阅垫到指定字节数：注释不计入源条目，
// 解析结果与未填充时一致，只放大请求体。
func paddedSubscription(targetBytes int) string {
	var builder strings.Builder
	builder.WriteString(fixtureSubscription())
	builder.WriteString("\n")
	line := "# " + strings.Repeat("p", 1021) + "\n"
	for builder.Len() < targetBytes {
		builder.WriteString(line)
	}
	return builder.String()
}

func importBody(t *testing.T, kind, name, content string) string {
	t.Helper()
	payload := map[string]string{"kind": kind, "content": content}
	if name != "" {
		payload["name"] = name
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("编码请求体失败: %v", err)
	}
	return string(encoded)
}

func TestImportAcceptsContentBetweenOneAndFourMiB(t *testing.T) {
	server := newStoreServer(t, nil)
	// 3 MiB：超过旧的 1 MiB 截断，仍在 4 MiB 内容上限之内。
	content := paddedSubscription(3 << 20)
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken,
		importBody(t, "file", "big-clash.yaml", content))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("3 MiB 内容应导入成功（201），实际 %d：%.200s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Subscription struct {
			Name string `json:"name"`
		} `json:"subscription"`
		Imported int `json:"imported"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if payload.Imported != 2 {
		t.Fatalf("填充注释不应改变解析结果：imported=%d，期望 2", payload.Imported)
	}
	if payload.Subscription.Name != "big-clash.yaml" {
		t.Fatalf("订阅名应保留完整文件名，实际 %q", payload.Subscription.Name)
	}
}

func TestImportAcceptsFourMiBContentWithJSONEscaping(t *testing.T) {
	server := newStoreServer(t, nil)
	// 恰好 4 MiB 的内容：换行在 JSON 里转义成两个字节，请求体会略大于 4 MiB，
	// 上限必须给转义留出余量，否则「4 MiB 以内」的承诺在边界上失效。
	content := paddedSubscription(maxSubscriptionBytes)
	content = content[:maxSubscriptionBytes]
	body := importBody(t, "paste", "", content)
	if len(body) <= maxSubscriptionBytes {
		t.Fatalf("测试前提：请求体应大于 4 MiB，实际 %d", len(body))
	}
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, body)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("4 MiB 内容应导入成功（201），实际 %d：%.200s", recorder.Code, recorder.Body.String())
	}
}

func TestImportRejectsContentOverFourMiBAsTooLarge(t *testing.T) {
	server := newStoreServer(t, nil)
	content := paddedSubscription(maxSubscriptionBytes + 2048)
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken,
		importBody(t, "paste", "", content))
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超过 4 MiB 应返回 413，实际 %d：%.200s", recorder.Code, recorder.Body.String())
	}
	if code := decodeError(t, recorder).Error.Code; code != "TOO_LARGE" {
		t.Fatalf("错误码应为 TOO_LARGE，实际 %q", code)
	}
}

func TestImportRejectsOversizedBodyAsTooLargeNotInvalidJSON(t *testing.T) {
	server := newStoreServer(t, nil)
	// 请求体本身超过路由上限：如实返回 413 TOO_LARGE，不再伪装成「不是合法 JSON」。
	body := `{"kind":"paste","content":"` + strings.Repeat("a", maxImportBodyBytes) + `"}`
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, body)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限请求体应返回 413，实际 %d：%.200s", recorder.Code, recorder.Body.String())
	}
	if code := decodeError(t, recorder).Error.Code; code != "TOO_LARGE" {
		t.Fatalf("错误码应为 TOO_LARGE，实际 %q", code)
	}
}

func TestImportStillRejectsMalformedJSONAsInvalidBody(t *testing.T) {
	server := newStoreServer(t, nil)
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, `{"kind":"paste",`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("残缺 JSON 应返回 400，实际 %d", recorder.Code)
	}
	if code := decodeError(t, recorder).Error.Code; code != "INVALID_BODY" {
		t.Fatalf("错误码应为 INVALID_BODY，实际 %q", code)
	}
}
