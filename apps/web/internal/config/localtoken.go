// 本机 CLI 与常驻服务之间的专用令牌。
//
// 为什么要一个独立令牌，而不是复用 CF_MCP_TOKEN：
//   - CF_MCP_TOKEN 面向外部自动化客户端，必须由用户手工配置，
//     且通常会被写进各种客户端配置文件里——不适合当作「本机免配置」的凭据；
//   - 本机复用的前提是「开箱即用」，令牌必须由程序自己生成并维护；
//   - 两者的暴露面不同：本机令牌一旦泄露，攻击者仍需能连上回环端口。
//
// 令牌落在数据目录下的独立文件，权限收紧到仅属主可读。
// 删除该文件即可吊销——下次启动会重新生成，旧令牌随之失效。
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// localTokenFileName 是令牌文件名。
const localTokenFileName = "local-token"

// LocalTokenPath 返回令牌文件路径（位于数据目录内）。
func LocalTokenPath(dataDir string) string {
	return filepath.Join(dataDir, localTokenFileName)
}

// LoadOrCreateLocalToken 读取本机令牌，不存在则生成一个。
//
// 返回值可能为空字符串：调用方显式关闭了复用（NoAutoSpawn）时不需要令牌，
// 此时由调用方决定跳过，而不是在这里偷偷生成一个没人用的凭据文件。
func LoadOrCreateLocalToken(dataDir string) (string, error) {
	path := LocalTokenPath(dataDir)

	// 已有令牌直接复用：反复重新生成会让正在运行的 serve 与 CLI 失配，
	// 表现为「明明刚还好的，突然就 401 了」，很难排查。
	if raw, err := os.ReadFile(path); err == nil {
		if token := strings.TrimSpace(string(raw)); token != "" {
			return token, nil
		}
		// 文件存在但为空：多半是上次写入中断，往下重新生成覆盖。
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("读取本机令牌失败：%w", err)
	}

	token, err := randomToken()
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("创建数据目录失败：%w", err)
	}
	// 0600：仅属主可读写。这个令牌等价于本机对 Cloudflare 的完全访问权，
	// 同机其他用户不该能读到。
	//
	// 注意 Windows：os.WriteFile 的权限位在 Windows 上不生效，实际保护
	// 来自数据目录本身的 ACL（默认位于 %LOCALAPPDATA%，已是当前用户私有）。
	// 这里不再调 icacls：为一层冗余保护引入一套 ACL 操作与回退逻辑，
	// 反而容易留下权限没设对又看不出来的文件。
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("写入本机令牌失败：%w", err)
	}

	return token, nil
}

// randomToken 生成 32 字节随机令牌（hex 编码后 64 字符）。
//
// 用 crypto/rand 而不是 math/rand：这个字符串就是凭据本身，
// 可预测的随机数等于没有凭据。
func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成随机令牌失败：%w", err)
	}
	return hex.EncodeToString(buf), nil
}
