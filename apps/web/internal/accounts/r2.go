package accounts

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// R2 的 S3 兼容凭据管理。
//
// 为什么与 accounts 分开存：
//   Cloudflare API Token（cfat_/cfut_）和 R2 的 Access Key 是两套完全独立的凭据体系。
//   前者调 REST API（管 DNS、Tunnel、举报），后者走 S3 协议（只能读写存储桶对象）。
//   混在一张表里会让「一行 = 一个可操作账户」的语义变模糊，
//   也会让「这串密钥能干什么」变得难以判断。
//
// 关联键用 account_id 而非账户名：账户改名后 R2 凭据不应失联。

// R2Credential 是某个账户的 R2 S3 凭据。
type R2Credential struct {
	ID     int64  `json:"-"`
	// AccountID 关联到 accounts.account_id，一个账户至多一份凭据
	AccountID string `json:"account_id"`
	// AccessKey 是 S3 的 Access Key ID
	AccessKey string `json:"access_key"`
	// SecretKey 是 S3 的 Secret Access Key。对外展示时务必脱敏。
	SecretKey string `json:"secret_key"`
	// Endpoint 形如 https://<account_id>.r2.cloudflarestorage.com
	Endpoint  string `json:"endpoint"`
	Note      string `json:"note"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// maskSecret 对密钥做脱敏，只保留首尾若干字符以便辨认。
func maskSecret(s string) string {
	if s == "" {
		return "(空)"
	}
	if len(s) <= 8 {
		return "***"
	}
	return s[:4] + "…" + s[len(s)-4:]
}

// Masked 返回脱敏后的副本，用于任何对外输出。
func (r R2Credential) Masked() R2Credential {
	r.SecretKey = maskSecret(r.SecretKey)
	r.AccessKey = MaskToken(r.AccessKey)
	return r
}

// UpsertR2 新增或更新某个账户的 R2 凭据。
//
// 用 account_id 做唯一键：同一个账户重复保存视为更新，
// 避免「不小心存了两份，不知道哪份生效」。
func (s *Store) UpsertR2(c R2Credential) (R2Credential, error) {
	accountID := strings.TrimSpace(c.AccountID)
	if accountID == "" {
		return R2Credential{}, errors.New("account_id 不能为空")
	}
	accessKey := strings.TrimSpace(c.AccessKey)
	if accessKey == "" {
		return R2Credential{}, errors.New("Access Key 不能为空")
	}
	secretKey := strings.TrimSpace(c.SecretKey)
	if secretKey == "" {
		return R2Credential{}, errors.New("Secret Access Key 不能为空")
	}

	now := time.Now().UTC().Format(time.RFC3339)
	endpoint := strings.TrimSpace(c.Endpoint)
	// 未填端点时按 Cloudflare 的固定格式推导，省得用户自己拼
	if endpoint == "" {
		endpoint = "https://" + accountID + ".r2.cloudflarestorage.com"
	}

	_, err := s.db.Exec(
		`INSERT INTO r2_credentials (account_id, access_key, secret_key, endpoint, note, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(account_id) DO UPDATE SET
		   access_key = excluded.access_key,
		   secret_key = excluded.secret_key,
		   endpoint   = excluded.endpoint,
		   note       = excluded.note,
		   updated_at = excluded.updated_at`,
		accountID, accessKey, secretKey, endpoint, strings.TrimSpace(c.Note), now, now,
	)
	if err != nil {
		return R2Credential{}, fmt.Errorf("保存 R2 凭据失败：%w", err)
	}

	return R2Credential{
		AccountID: accountID, AccessKey: accessKey, SecretKey: secretKey,
		Endpoint: endpoint, Note: strings.TrimSpace(c.Note),
		CreatedAt: now, UpdatedAt: now,
	}, nil
}

// GetR2 按 account_id 读取 R2 凭据。找不到返回 (零值, false, nil)。
func (s *Store) GetR2(accountID string) (R2Credential, bool, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return R2Credential{}, false, nil
	}

	var c R2Credential
	err := s.db.QueryRow(
		`SELECT id, account_id, access_key, secret_key, endpoint, note, created_at, updated_at
		 FROM r2_credentials WHERE account_id = ?`, accountID,
	).Scan(&c.ID, &c.AccountID, &c.AccessKey, &c.SecretKey, &c.Endpoint,
		&c.Note, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return R2Credential{}, false, nil
	}
	if err != nil {
		return R2Credential{}, false, fmt.Errorf("读取 R2 凭据失败：%w", err)
	}
	return c, true, nil
}

// ListR2 返回 account_id -> R2 凭据 的映射，供列表页一次性取全。
//
// 返回明文凭据；调用方负责在输出前调用 Masked()。
func (s *Store) ListR2() (map[string]R2Credential, error) {
	rows, err := s.db.Query(
		`SELECT id, account_id, access_key, secret_key, endpoint, note, created_at, updated_at
		 FROM r2_credentials`)
	if err != nil {
		return nil, fmt.Errorf("查询 R2 凭据失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]R2Credential{}
	for rows.Next() {
		var c R2Credential
		if err := rows.Scan(&c.ID, &c.AccountID, &c.AccessKey, &c.SecretKey,
			&c.Endpoint, &c.Note, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取 R2 凭据行失败：%w", err)
		}
		out[c.AccountID] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 R2 凭据失败：%w", err)
	}
	return out, nil
}

// DeleteR2 删除某个账户的 R2 凭据。不存在时返回 false，不视为错误。
func (s *Store) DeleteR2(accountID string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM r2_credentials WHERE account_id = ?`,
		strings.TrimSpace(accountID))
	if err != nil {
		return false, fmt.Errorf("删除 R2 凭据失败：%w", err)
	}
	// 用受影响行数判断是否真的删掉了，而不是 res 是否非 nil——
	// res 永远不为 nil，拿它判断会让「删不存在的记录」也报成功。
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("确认删除结果失败：%w", err)
	}
	return n > 0, nil
}

// deleteR2ForAccount 在事务内清理某账户的 R2 凭据。
func deleteR2ForAccount(tx *sql.Tx, accountID string) error {
	if strings.TrimSpace(accountID) == "" {
		return nil
	}
	if _, err := tx.Exec(`DELETE FROM r2_credentials WHERE account_id = ?`, accountID); err != nil {
		return fmt.Errorf("清理 R2 凭据失败：%w", err)
	}
	return nil
}
