package accounts

import (
	"path/filepath"
	"testing"
)

// 建表语句完整性测试。
//
// 这些表曾经在重构中被误删了 CREATE TABLE 语句，只留下注释与其它代码的引用。
// 已存在的数据库看不出问题（表早就在了），但全新部署会立刻失败：
//   no such table: account_summaries / account_snapshot_history
//
// 这类缺陷只在「新环境」暴露，而新环境恰恰是部署时最不想出问题的地方。
// 因此这里对所有必需的表逐一断言。

// TestSchemaCreatesAllTables 验证全新数据库建出全部必需的表。
func TestSchemaCreatesAllTables(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "schema.db"))
	if err != nil {
		t.Fatalf("打开全新数据库失败: %v", err)
	}
	defer func() { _ = store.Close() }()

	// 这些表分别在什么场景下被读写：
	//   accounts                账户凭据
	//   account_groups          侧边栏文件夹（支持多级）
	//   r2_credentials          R2 的 S3 凭据
	//   account_summaries       最新摘要快照（侧边栏首屏）
	//   account_snapshot_history 摘要历史（「和历史比」）
	//   abuse_snapshots         举报快照（巡检基线 + 首页通告）
	//   mail_settings           邮件通知配置
	wanted := []string{
		"accounts",
		"account_groups",
		"r2_credentials",
		"account_summaries",
		"account_snapshot_history",
		"abuse_snapshots",
		"mail_settings",
	}

	for _, name := range wanted {
		ok, err := tableExists(store.db, name)
		if err != nil {
			t.Fatalf("检查表 %s 失败: %v", name, err)
		}
		if !ok {
			t.Errorf("表 %s 未创建——建表语句可能被误删，全新部署会失败", name)
		}
	}
}

// TestSummaryTablesWritable 验证摘要相关两张表真的可以写入。
//
// 仅「表存在」还不够：字段名与代码里的 INSERT/SELECT 对不上时，
// 表建出来了却每次读写都报错。这里走真实方法，确认字段是匹配的。
func TestSummaryTablesWritable(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "summary.db"))
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	defer func() { _ = store.Close() }()

	// account_summaries 写入
	if err := store.SaveSummary(SummarySnapshot{
		AccountID: "accid1",
		Name:      "acc1",
		Payload:   []byte(`{"zoneCount":1}`),
	}); err != nil {
		t.Fatalf("保存摘要失败: %v", err)
	}
	sums, err := store.LoadSummaries()
	if err != nil {
		t.Fatalf("读取摘要失败: %v", err)
	}
	if len(sums) == 0 {
		t.Error("摘要应至少有一条")
	}

	// account_snapshot_history 写入
	if err := store.AppendSnapshotHistory(HistorySnapshot{
		AccountID: "accid1",
		Name:      "acc1",
		Payload:   []byte(`{"zoneCount":1}`),
	}, 10); err != nil {
		t.Fatalf("追加快照历史失败: %v", err)
	}
	hist, err := store.ListSnapshotHistory("accid1", 10)
	if err != nil {
		t.Fatalf("读取快照历史失败: %v", err)
	}
	if len(hist) == 0 {
		t.Error("快照历史应至少有一条")
	}
}

// TestMailSettingsTableWritable 验证邮件配置表可读写。
func TestMailSettingsTableWritable(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "mail.db"))
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	defer func() { _ = store.Close() }()

	if err := store.SaveMailSettings(MailSettings{
		Enabled:  true,
		Host:     "smtp.example.com",
		Port:     465,
		Username: "u",
		Password: "p",
		ToAddrs:  "a@x.com",
		TLSMode:  MailTLSModeSSL,
	}); err != nil {
		t.Fatalf("保存邮件配置失败: %v", err)
	}
	got, err := store.LoadMailSettings()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if got.Host != "smtp.example.com" {
		t.Errorf("配置未正确保存: %+v", got)
	}
}
