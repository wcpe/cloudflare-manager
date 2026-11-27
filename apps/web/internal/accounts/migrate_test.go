package accounts

import (
	"os"
	"path/filepath"
	"testing"
)

// 写一个临时旧格式文件，返回路径。
func writeLegacyFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "accounts.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入旧文件失败: %v", err)
	}
	return path
}

func TestMigrateFromJSONWrapped(t *testing.T) {
	s := newTestStore(t)
	src := writeLegacyFile(t, `{"accounts":[
		{"name":"公司A","token":"cfat_aaaaaaaaaaaaaaaa","account_id":"acc-a","note":"备注A"},
		{"name":"个人","token":"cfut_bbbbbbbbbbbbbbbb"}
	]}`)

	result, err := MigrateFromFile(s, src)
	if err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	if result.Imported != 2 {
		t.Errorf("应导入 2 个，实际 %d", result.Imported)
	}

	list, _ := s.Load()
	if len(list) != 2 {
		t.Fatalf("库中应有 2 个账户，实际 %d", len(list))
	}
	got, ok, _ := s.Get("公司A")
	if !ok || got.AccountID != "acc-a" || got.Note != "备注A" {
		t.Errorf("导入后字段不符: %+v", got)
	}
}

func TestMigrateFromJSONBareArray(t *testing.T) {
	s := newTestStore(t)
	src := writeLegacyFile(t, `[{"name":"A","token":"cfut_cccccccccccccccc"}]`)

	result, err := MigrateFromFile(s, src)
	if err != nil {
		t.Fatalf("裸数组应可迁移: %v", err)
	}
	if result.Imported != 1 {
		t.Errorf("应导入 1 个，实际 %d", result.Imported)
	}
}

func TestMigrateFromTextFormat(t *testing.T) {
	s := newTestStore(t)
	src := writeLegacyFile(t, `# 注释行应被忽略
公司C | cfut_cccccccccccccccc | acc-c

个人D | cfut_dddddddddddddddd
`)

	result, err := MigrateFromFile(s, src)
	if err != nil {
		t.Fatalf("文本格式应可迁移: %v", err)
	}
	if result.Imported != 2 {
		t.Errorf("应导入 2 个，实际 %d", result.Imported)
	}

	got, ok, _ := s.Get("公司C")
	if !ok || got.AccountID != "acc-c" {
		t.Errorf("第一行字段不符: %+v", got)
	}
}

// 数据库非空时应跳过迁移，避免覆盖已有数据
func TestMigrateSkipsWhenNotEmpty(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, "已有账户", "cfat_aaaaaaaaaaaaaaaaaaaa", "")

	src := writeLegacyFile(t, `{"accounts":[{"name":"新账户","token":"cfat_bbbbbbbbbbbbbbbbbbbb"}]}`)
	result, err := MigrateFromFile(s, src)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if result.Imported != 0 {
		t.Errorf("库非空时不应导入，实际导入 %d", result.Imported)
	}

	// 原有账户不受影响
	if _, ok, _ := s.Get("已有账户"); !ok {
		t.Error("原有账户不应丢失")
	}
	if _, ok, _ := s.Get("新账户"); ok {
		t.Error("新账户不应被导入")
	}
}

// 源文件不存在是正常情况，不应报错
func TestMigrateMissingFile(t *testing.T) {
	s := newTestStore(t)
	result, err := MigrateFromFile(s, filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("文件不存在不应报错: %v", err)
	}
	if result.Imported != 0 {
		t.Errorf("不应导入任何账户")
	}
}

func TestMigrateEmptyFile(t *testing.T) {
	s := newTestStore(t)
	src := writeLegacyFile(t, "   \n\n  ")

	result, err := MigrateFromFile(s, src)
	if err != nil {
		t.Fatalf("空文件不应报错: %v", err)
	}
	if result.Imported != 0 {
		t.Errorf("空文件不应导入账户")
	}
}

// 旧文件里有重名时，跳过重复项而不是整体失败
func TestMigrateDuplicateNames(t *testing.T) {
	s := newTestStore(t)
	src := writeLegacyFile(t, `{"accounts":[
		{"name":"同名","token":"cfat_aaaaaaaaaaaaaaaaaaaa"},
		{"name":"同名","token":"cfat_bbbbbbbbbbbbbbbbbbbb"}
	]}`)

	result, err := MigrateFromFile(s, src)
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if result.Imported != 1 || result.Skipped != 1 {
		t.Errorf("应导入 1 跳过 1，实际导入 %d 跳过 %d", result.Imported, result.Skipped)
	}
}

// 迁移不应删除源文件，保留作为回滚依据
func TestMigrateKeepsSourceFile(t *testing.T) {
	s := newTestStore(t)
	src := writeLegacyFile(t, `{"accounts":[{"name":"A","token":"cfat_aaaaaaaaaaaaaaaaaaaa"}]}`)

	if _, err := MigrateFromFile(s, src); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}

	if _, err := os.Stat(src); err != nil {
		t.Errorf("源文件应保留: %v", err)
	}
}

// 旧 JSON 缺少必要字段时，Create 会拒绝，迁移应整体失败并说明原因
func TestMigrateRejectsInvalidAccount(t *testing.T) {
	s := newTestStore(t)
	src := writeLegacyFile(t, `{"accounts":[{"name":"缺token"}]}`)

	_, err := MigrateFromFile(s, src)
	if err == nil {
		t.Fatal("缺 token 的账户应导致迁移失败")
	}
}
