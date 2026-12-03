//go:build darwin

package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRelativeDataDirReturnsConsistentPaths(t *testing.T) {
	// 创建fixture
	fixture := newM4Fixture(t)

	// 创建临时基础目录并cd到这个目录（模拟应用从某个目录启动）
	baseDir := t.TempDir()
	oldCwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取当前工作目录失败: %v", err)
	}
	if err := os.Chdir(baseDir); err != nil {
		t.Fatalf("切换到临时目录失败: %v", err)
	}
	defer func() { _ = os.Chdir(oldCwd) }()

	// 使用简单的相对路径（不含..，不会被安全检查拒绝）
	relPath := "./testdata"

	// 重新创建Server，使用相对DataDir
	fixture.server = newTestServer(t, func(opts *Options) {
		opts.Store = fixture.store
		opts.Runs = fixture.runner
		opts.DataDir = relPath // 使用相对路径
	})

	// 发送备份请求（handleSaveBackup不需要body，自动从store生成）
	recorder := doRequest(fixture.server, http.MethodPost, "/api/v1/backup/save", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建备份应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}

	// 解析响应
	var response struct {
		Path      string `json:"path"`
		FileName  string `json:"fileName"`
		Dir       string `json:"dir"`
		Bytes     int    `json:"bytes"`
		CreatedAt string `json:"createdAt"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	backupPath := response.Path
	backupDir := response.Dir

	// 验证1：path应该存在（文件实际创建）
	if _, err := os.Stat(backupPath); err != nil {
		t.Errorf("备份文件不存在: %s, 错误: %v", backupPath, err)
	}

	// 验证2：dir应该等于filepath.Dir(path) - 核心契约
	expectedDir := filepath.Dir(backupPath)
	if backupDir != expectedDir {
		t.Errorf("备份 dir 字段应与 path 的目录一致\ndir: %s\nfilepath.Dir(path): %s\npath: %s",
			backupDir, expectedDir, backupPath)
	}

	// 验证3：即使DataDir是相对路径，返回的path应该是绝对路径
	if !filepath.IsAbs(backupPath) {
		t.Errorf("即使DataDir是相对路径，返回的path也应该是绝对路径，实际: %s", backupPath)
	}

	// 验证4：dir也应该是绝对路径
	if !filepath.IsAbs(backupDir) {
		t.Errorf("即使DataDir是相对路径，返回的dir也应该是绝对路径，实际: %s", backupDir)
	}

	// 验证5：fileName应该是path的basename
	if filepath.Base(backupPath) != response.FileName {
		t.Errorf("fileName应该是path的basename\nfileName: %s\nfilepath.Base(path): %s",
			response.FileName, filepath.Base(backupPath))
	}

	t.Logf("相对DataDir: %s", relPath)
	t.Logf("返回的path: %s (绝对路径: %v)", backupPath, filepath.IsAbs(backupPath))
	t.Logf("返回的dir:  %s (绝对路径: %v)", backupDir, filepath.IsAbs(backupDir))
	t.Logf("契约验证: dir == filepath.Dir(path): %v", backupDir == filepath.Dir(backupPath))
}

func TestExportDefaultTMPDIRReturnsAliasPath(t *testing.T) {
	tempDir := t.TempDir()
	if !strings.HasPrefix(tempDir, "/var/") {
		t.Skipf("临时目录 %s 不在 /var 下，跳过默认 TMPDIR 路径契约测试", tempDir)
	}

	fixture := newM4Fixture(t)
	draft := `{"draft":{"template":"minimal","nodeIds":["` + fixture.nodes[0].ID + `"],"mixedPort":7890}}`

	recorder := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports", draft)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("创建导出应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	exportPath := payload.Path
	if !strings.HasPrefix(exportPath, "/var/") {
		t.Errorf("默认 TMPDIR 下导出应返回 /var 别名路径，实际: %s", exportPath)
	}

	if !strings.Contains(exportPath, "/exports/") {
		t.Errorf("导出应在 exports 子目录，实际: %s", exportPath)
	}

	physicalPath := strings.Replace(exportPath, "/var", "/private/var", 1)
	aliasInfo, err := os.Stat(exportPath)
	if err != nil {
		t.Fatalf("通过别名路径访问导出文件失败: %v", err)
	}
	physicalInfo, err := os.Stat(physicalPath)
	if err != nil {
		t.Fatalf("通过物理路径访问导出文件失败: %v", err)
	}
	if !os.SameFile(aliasInfo, physicalInfo) {
		t.Errorf("别名路径和物理路径应指向同一文件（同 inode）")
	}

	content, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatalf("读取导出文件失败: %v", err)
	}
	if len(content) == 0 {
		t.Errorf("导出文件不应为空")
	}
}

func TestBackupDefaultTMPDIRReturnsAliasPath(t *testing.T) {
	tempDir := t.TempDir()
	if !strings.HasPrefix(tempDir, "/var/") {
		t.Skipf("临时目录 %s 不在 /var 下，跳过默认 TMPDIR 路径契约测试", tempDir)
	}

	fixture := newM4Fixture(t)

	recorder := doRequest(fixture.server, http.MethodPost, "/api/v1/backup/save", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("保存备份应 201，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Path string `json:"path"`
		Dir  string `json:"dir"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}

	backupPath := payload.Path
	if !strings.HasPrefix(backupPath, "/var/") {
		t.Errorf("默认 TMPDIR 下备份应返回 /var 别名路径，实际: %s", backupPath)
	}

	backupDir := payload.Dir
	if !strings.HasPrefix(backupDir, "/var/") {
		t.Errorf("默认 TMPDIR 下备份目录应返回 /var 别名路径，实际: %s", backupDir)
	}

	physicalPath := strings.Replace(backupPath, "/var", "/private/var", 1)
	aliasInfo, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("通过别名路径访问备份文件失败: %v", err)
	}
	physicalInfo, err := os.Stat(physicalPath)
	if err != nil {
		t.Fatalf("通过物理路径访问备份文件失败: %v", err)
	}
	if !os.SameFile(aliasInfo, physicalInfo) {
		t.Errorf("别名路径和物理路径应指向同一文件（同 inode）")
	}

	content, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatalf("读取备份文件失败: %v", err)
	}
	if len(content) == 0 {
		t.Errorf("备份文件不应为空")
	}

	expectedBackupDir := filepath.Dir(backupPath)
	if backupDir != expectedBackupDir {
		t.Errorf("备份 dir 字段应与 path 的目录一致\ndir: %s\npath 目录: %s", backupDir, expectedBackupDir)
	}
}
