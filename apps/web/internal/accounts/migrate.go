package accounts

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// MigrateResult 描述一次导入的结果。
type MigrateResult struct {
	// Imported 是成功导入的账户数
	Imported int
	// Skipped 是因重名被跳过的数量
	Skipped int
	// Source 是源文件路径
	Source string
}

// MigrateFromFile 从旧的 accounts.json 导入账户。
//
// 只在数据库为空时执行，避免覆盖已有数据。
// 成功后不改动源文件——保留它作为回滚依据，由使用者自行决定何时删除。
func MigrateFromFile(store *Store, path string) (MigrateResult, error) {
	result := MigrateResult{Source: path}

	// 数据库非空时直接跳过，不打扰使用者
	count, err := store.Count()
	if err != nil {
		return result, err
	}
	if count > 0 {
		return result, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return result, nil // 没有旧文件是正常情况
		}
		return result, fmt.Errorf("读取旧账户文件失败：%w", err)
	}

	text := strings.TrimSpace(string(raw))
	if text == "" {
		return result, nil
	}

	var list []Account
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		list, err = parseJSONLegacy(raw)
	} else {
		list, err = parseTextLegacy(text)
	}
	if err != nil {
		return result, fmt.Errorf("解析旧账户文件失败：%w", err)
	}

	for _, a := range list {
		_, err := store.Create(a)
		if err != nil {
			if err == ErrDuplicateName {
				result.Skipped++
				continue
			}
			return result, fmt.Errorf("导入账户 %s 失败：%w", a.Name, err)
		}
		result.Imported++
	}
	return result, nil
}

// 旧格式的 JSON 结构，保留在迁移路径里。
type legacyJSONFile struct {
	Accounts []legacyJSONAccount `json:"accounts"`
}

type legacyJSONAccount struct {
	Name      string `json:"name"`
	Token     string `json:"token"`
	AccountID string `json:"account_id"`
	Note      string `json:"note"`
}

// parseJSONLegacy 解析旧 JSON 格式，兼容裸数组与对象包裹两种写法。
func parseJSONLegacy(raw []byte) ([]Account, error) {
	var bare []legacyJSONAccount
	if err := json.Unmarshal(raw, &bare); err == nil && bare != nil {
		return toAccounts(bare), nil
	}

	var wrapped legacyJSONFile
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return toAccounts(wrapped.Accounts), nil
}

func toAccounts(items []legacyJSONAccount) []Account {
	out := make([]Account, 0, len(items))
	for _, it := range items {
		out = append(out, Account{
			Name:      strings.TrimSpace(it.Name),
			Token:     strings.TrimSpace(it.Token),
			AccountID: strings.TrimSpace(it.AccountID),
			Note:      strings.TrimSpace(it.Note),
		})
	}
	return out
}

// parseTextLegacy 解析「名称 | token | account_id | 备注」格式。
func parseTextLegacy(text string) ([]Account, error) {
	var out []Account
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		parts := strings.Split(trimmed, "|")
		if len(parts) < 2 {
			return nil, fmt.Errorf("第 %d 行格式应为「名称 | token | account_id(可选)」", i+1)
		}
		var accountID, note string
		if len(parts) > 2 {
			accountID = strings.TrimSpace(parts[2])
		}
		if len(parts) > 3 {
			note = strings.TrimSpace(parts[3])
		}
		out = append(out, Account{
			Name:      strings.TrimSpace(parts[0]),
			Token:     strings.TrimSpace(parts[1]),
			AccountID: accountID,
			Note:      note,
		})
	}
	return out, nil
}
