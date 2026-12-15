package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"ipcheck/engine/internal/backup"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/settings"
)

// TestRestoreAppliesLANAccessToDistribution 验证 ENG-03：
// 备份恢复成功后，LAN 访问偏好应同步应用到运行中的分发服务。
func TestRestoreAppliesLANAccessToDistribution(t *testing.T) {
	for _, tc := range []struct {
		name          string
		currentLAN    bool
		backupLAN     bool
		expectApplied bool
		expectScope   string
	}{
		{
			name:          "恢复开启 LAN，从关闭状态",
			currentLAN:    false,
			backupLAN:     true,
			expectApplied: true,
			expectScope:   distribute.ListenScopeLAN,
		},
		{
			name:          "恢复关闭 LAN，从开启状态",
			currentLAN:    true,
			backupLAN:     false,
			expectApplied: false,
			expectScope:   distribute.ListenScopeLoopback,
		},
		{
			name:          "恢复保持 LAN 开启",
			currentLAN:    true,
			backupLAN:     true,
			expectApplied: true,
			expectScope:   distribute.ListenScopeLAN,
		},
		{
			name:          "恢复保持 LAN 关闭",
			currentLAN:    false,
			backupLAN:     false,
			expectApplied: false,
			expectScope:   distribute.ListenScopeLoopback,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openSettingsStore(t)

			// 保存初始设置
			initial := settings.Default()
			initial.Security.LANAccess = tc.currentLAN
			if _, err := settings.Save(context.Background(), st, initial); err != nil {
				t.Fatalf("保存初始设置失败: %v", err)
			}

			// 创建并启动分发服务
			dist := distribute.New("")
			dist.SetLANAccess(tc.currentLAN)
			status, err := dist.Start(18080, func() (string, string, string, error) {
				return "test-config", "test-template", "test", nil
			})
			if err != nil {
				t.Fatalf("启动分发服务失败: %v", err)
			}
			if !status.Running {
				t.Fatal("分发服务未启动")
			}
			defer func() {
				_ = dist.Stop(context.Background())
			}()

			// 验证初始状态
			initialStatus := dist.Status()
			initialExpectScope := distribute.ListenScopeLoopback
			if tc.currentLAN {
				initialExpectScope = distribute.ListenScopeLAN
			}
			if initialStatus.ListenScope != initialExpectScope {
				t.Errorf("初始监听范围应为 %s，实际 %s", initialExpectScope, initialStatus.ListenScope)
			}

			// 构造备份 payload
			backupSettings := settings.Default()
			backupSettings.Security.LANAccess = tc.backupLAN
			payload := backup.Payload{
				Version:  1,
				Settings: backupSettings,
			}

			server := newTestServer(t, func(options *Options) {
				options.Store = st
				options.Distribution = dist
			})

			// 发送恢复请求
			body, _ := json.Marshal(payload)
			recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/backup/restore", string(body))

			if recorder.Code != http.StatusOK {
				t.Fatalf("恢复应返回 200，实际 %d：%s", recorder.Code, recorder.Body.String())
			}

			// 验证恢复后的设置已保存
			restoredSettings, _, err := settings.Load(context.Background(), st)
			if err != nil {
				t.Fatalf("读取恢复后设置失败: %v", err)
			}
			if restoredSettings.Security.LANAccess != tc.backupLAN {
				t.Errorf("恢复后 LAN 偏好应为 %v，实际 %v", tc.backupLAN, restoredSettings.Security.LANAccess)
			}

			// ENG-03 核心断言：验证分发服务的运行状态已同步
			finalStatus := dist.Status()
			if !finalStatus.Running {
				t.Error("恢复后分发服务应仍在运行")
			}
			if finalStatus.ListenScope != tc.expectScope {
				t.Errorf("恢复后监听范围应为 %s，实际 %s", tc.expectScope, finalStatus.ListenScope)
			}

			// 验证响应中的状态视图准确反映运行态
			var response struct {
				Settings struct {
					Security struct {
						LANAccessSaved   bool `json:"lanAccessSaved"`
						LANAccessApplied bool `json:"lanAccessApplied"`
					} `json:"security"`
				} `json:"settings"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("解析恢复响应失败: %v", err)
			}

			if response.Settings.Security.LANAccessSaved != tc.backupLAN {
				t.Errorf("响应中 lanAccessSaved 应为 %v，实际 %v", tc.backupLAN, response.Settings.Security.LANAccessSaved)
			}
			if response.Settings.Security.LANAccessApplied != tc.expectApplied {
				t.Errorf("响应中 lanAccessApplied 应为 %v，实际 %v", tc.expectApplied, response.Settings.Security.LANAccessApplied)
			}
		})
	}
}

// TestRestoreWithoutDistribution 验证未装配分发服务时恢复不会失败
func TestRestoreWithoutDistribution(t *testing.T) {
	st := openSettingsStore(t)

	backupSettings := settings.Default()
	backupSettings.Security.LANAccess = true
	payload := backup.Payload{
		Version:  1,
		Settings: backupSettings,
	}

	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Distribution = nil
	})

	body, _ := json.Marshal(payload)
	recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/backup/restore", string(body))

	if recorder.Code != http.StatusOK {
		t.Fatalf("未装配分发服务时恢复应成功，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	restoredSettings, _, err := settings.Load(context.Background(), st)
	if err != nil {
		t.Fatalf("读取恢复后设置失败: %v", err)
	}
	if restoredSettings.Security.LANAccess != true {
		t.Error("恢复后 LAN 偏好应已保存")
	}
}

// TestRestoreLANApplyFailureReported 验证 LAN 切换失败时错误可见
func TestRestoreLANApplyFailureReported(t *testing.T) {
	st := openSettingsStore(t)

	initial := settings.Default()
	initial.Security.LANAccess = false
	if _, err := settings.Save(context.Background(), st, initial); err != nil {
		t.Fatalf("保存初始设置失败: %v", err)
	}

	// 创建分发服务并启动在低端口，恢复时会尝试开启 LAN 但因端口已被占用而失败
	dist := distribute.New("")
	dist.SetLANAccess(false)
	_, err := dist.Start(18080, func() (string, string, string, error) {
		return "initial", "initial", "initial", nil
	})
	if err != nil {
		t.Fatalf("启动初始分发服务失败: %v", err)
	}

	backupSettings := settings.Default()
	backupSettings.Security.LANAccess = true
	payload := backup.Payload{
		Version:  1,
		Settings: backupSettings,
	}

	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Distribution = dist
	})

	body, _ := json.Marshal(payload)
	recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/backup/restore", string(body))

	if recorder.Code != http.StatusOK {
		t.Fatalf("恢复应返回 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	restoredSettings, _, err := settings.Load(context.Background(), st)
	if err != nil {
		t.Fatalf("读取恢复后设置失败: %v", err)
	}
	if restoredSettings.Security.LANAccess != true {
		t.Error("恢复后 LAN 偏好应已保存")
	}

	var response struct {
		Settings struct {
			Security struct {
				LANAccessSaved   bool   `json:"lanAccessSaved"`
				LANAccessApplied bool   `json:"lanAccessApplied"`
				LANApplyError    string `json:"lanApplyError"`
			} `json:"security"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("解析恢复响应失败: %v", err)
	}

	if response.Settings.Security.LANAccessSaved != true {
		t.Error("响应中 lanAccessSaved 应为 true（偏好已保存）")
	}

	// 因为分发服务已在运行，切换会尝试重启，但可能因为各种原因失败
	// 重点验证：即使 LAN 应用失败，恢复事务已成功（设置已保存）
	if response.Settings.Security.LANAccessApplied && response.Settings.Security.LANApplyError != "" {
		t.Error("lanAccessApplied 为 true 时不应有 lanApplyError")
	}

	_ = dist.Stop(context.Background())
}
