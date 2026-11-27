package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 凭据的对称加密。
//
// 为什么需要它：Cloudflare 账户的登录密码必须能被读回原文给用户看
// （与登录口令不同——后者只需比对哈希）。这就排除了单向哈希，
// 只能做可逆加密。
//
// 密钥管理策略：
//   - 优先读环境变量 CF_SECRET_KEY（适合容器/K8s 注入）
//   - 否则在数据目录下生成随机密钥文件 secret.key（0600）
// 密钥与密文分开存放，数据库被单独拷走时密文无法解开。
//
// 加密算法：AES-256-GCM。带认证标签，密文被篡改会解密失败而不是返回垃圾。

// secretKeyFileName 是自动生成的密钥文件名。
const secretKeyFileName = "secret.key"

// secretKey 是进程内缓存的密钥，避免每次加解密都读文件。
var (
	secretKeyOnce sync.Once
	secretKeyVal  []byte
	secretKeyErr  error
)

// InitSecretKey 初始化加密密钥。应在服务启动时调用一次。
//
// dataDir 用于存放自动生成的密钥文件；为空时只依赖环境变量。
func InitSecretKey(dataDir string) error {
	secretKeyOnce.Do(func() {
		// 1. 环境变量优先：便于在多实例间共享同一密钥
		if raw := strings.TrimSpace(os.Getenv("CF_SECRET_KEY")); raw != "" {
			key := sha256.Sum256([]byte(raw))
			secretKeyVal = key[:]
			return
		}

		if strings.TrimSpace(dataDir) == "" {
			secretKeyErr = errors.New(
				"未配置加密密钥：请设置 CF_SECRET_KEY，或提供数据目录以自动生成")
			return
		}

		path := filepath.Join(dataDir, secretKeyFileName)

		// 2. 已有密钥文件则复用
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			raw, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
			if decErr != nil || len(raw) != 32 {
				secretKeyErr = fmt.Errorf("密钥文件格式不正确（%s），请删除后重启以重新生成", path)
				return
			}
			secretKeyVal = raw
			return
		}

		// 3. 首次运行：生成新密钥并落盘
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			secretKeyErr = fmt.Errorf("生成加密密钥失败：%w", err)
			return
		}
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			secretKeyErr = fmt.Errorf("创建数据目录失败：%w", err)
			return
		}
		encoded := base64.StdEncoding.EncodeToString(raw)
		if err := os.WriteFile(path, []byte(encoded), 0o600); err != nil {
			secretKeyErr = fmt.Errorf("写入密钥文件失败：%w", err)
			return
		}
		secretKeyVal = raw
	})
	return secretKeyErr
}

// SecretKeyReady 报告密钥是否已就绪。
func SecretKeyReady() bool {
	return len(secretKeyVal) == 32
}

// EncryptSecret 加密敏感文本，返回 base64 编码的密文。
//
// 空字符串原样返回空，表示「未设置」。这样上层可以区分
// 「没有密码」与「有密码但解密失败」。
func EncryptSecret(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if !SecretKeyReady() {
		return "", errors.New("加密密钥未初始化，无法保存敏感字段")
	}

	block, err := aes.NewCipher(secretKeyVal)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	// 每次加密用新的随机 nonce：GCM 的 nonce 复用会彻底破坏安全性
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}

	// nonce 前置拼在密文前，解密时再切出来
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptSecret 解密由 EncryptSecret 产出的密文。
func DecryptSecret(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	if !SecretKeyReady() {
		return "", errors.New("加密密钥未初始化，无法解密")
	}

	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("密文格式不正确：%w", err)
	}

	block, err := aes.NewCipher(secretKeyVal)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	ns := gcm.NonceSize()
	if len(data) < ns {
		return "", errors.New("密文长度不足，可能已损坏")
	}
	plain, err := gcm.Open(nil, data[:ns], data[ns:], nil)
	if err != nil {
		// 认证失败通常意味着密钥变了或密文被改动
		return "", errors.New("解密失败：密钥不匹配或数据已损坏")
	}
	return string(plain), nil
}
