package httpapi

import (
	"strings"
	"testing"
)

// 编码污染防护测试。
//
// 真实踩坑：用 curl -d '{"note":"中文"}' 提交时，Git Bash 把内容按 GBK 发出，
// 部分 GBK 字节序列恰好是合法 UTF-8，utf8.ValidString 放行，
// 解码后得到一堆 U+FFFD 替换字符，乱码被静默存进数据库，
// 直到界面上才被发现。
//
// 修复方式：显式拒绝含 U+FFFD 的文本。正常 UTF-8 文本不会包含它。

// TestValidateRejectsReplacementChar 验证备注与账户名都拒绝替换字符。
func TestValidateRejectsReplacementChar(t *testing.T) {
	// 这段字符串模拟真实污染结果：中文被 GBK 解码后再转 UTF-8 的产物
	const polluted = "ops@example.com \ufffd\ufffd\ufffd\ufffd\ufffd example.com\ufffd\ufffd"

	if err := validateAccountFields("正常账户", "cfat_aaaaaaaaaaaaaaaaaaaa", polluted); err == nil {
		t.Fatal("含替换字符的备注应被拒绝，否则乱码会被静默入库")
	}

	if err := validateAccountFields(polluted, "cfat_aaaaaaaaaaaaaaaaaaaa", "正常备注"); err == nil {
		t.Fatal("含替换字符的账户名应被拒绝")
	}
}

// TestValidateAcceptsNormalChinese 验证正常中文不会被误伤。
func TestValidateAcceptsNormalChinese(t *testing.T) {
	cases := []struct {
		name  string
		note  string
	}{
		{"OpsTeam", "OpsTeam@example.com 的账户（域名 example.com）"},
		{"主力账号", "备注：主力账号 · primary.example.com"},
		{"账户A", "包含中文标点：，。！？（）【】"},
	}
	for _, c := range cases {
		if err := validateAccountFields(c.name, "cfat_aaaaaaaaaaaaaaaaaaaa", c.note); err != nil {
			t.Errorf("正常中文不应被拒绝：name=%q note=%q err=%v", c.name, c.note, err)
		}
	}
}

// TestValidateRejectsInvalidUTF8 验证非法 UTF-8 字节被拒绝。
func TestValidateRejectsInvalidUTF8(t *testing.T) {
	// 0xff 不是合法 UTF-8 起始字节
	bad := "abc" + string([]byte{0xff, 0xfe}) + "def"
	if err := validateAccountFields("正常", "cfat_aaaaaaaaaaaaaaaaaaaa", bad); err == nil {
		t.Fatal("非法 UTF-8 应被拒绝")
	}
}

// TestNoPollutedRowsInDB 是一个回归守卫：
// 若测试环境接入真实数据库，这里能发现再次出现的污染。
// 当前只在函数层面校验，不访问数据库。
func TestReplacementCharDetection(t *testing.T) {
	if !strings.ContainsRune("abc\ufffddef", '\uFFFD') {
		t.Fatal("检测逻辑本身有问题")
	}
	if strings.ContainsRune("正常中文 abc", '\uFFFD') {
		t.Fatal("正常文本不应被判定为含替换字符")
	}
}
