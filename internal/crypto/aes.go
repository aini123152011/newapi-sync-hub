// Package crypto 提供基于 AES-256-GCM 的对称加密、解密与敏感凭据脱敏工具。
// 用于安全持久化上下游 New API 的登录密码、访问令牌（PAT）及本地数据库连接串。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"
)

// Box 封装由主密钥（Master Key）派生出的 32 字节 AES-256 密钥上下文。
type Box struct {
	key [32]byte // SHA-256 派生后的固定 32 字节密钥
}

// NewBox 根据传入的主密钥字符串创建加密盒实例。
// 若未配置主密钥，则回退至默认种子（生产环境建议通过 MASTER_KEY 环境变量注入随机密钥）。
func NewBox(secret string) *Box {
	if strings.TrimSpace(secret) == "" {
		secret = "newapi-sync-hub-default-master-key-change-me"
	}
	return &Box{key: sha256.Sum256([]byte(secret))}
}

// KeyBytes 返回 32 字节密钥副本，供 JWT 签名等模块复用。
func (b *Box) KeyBytes() []byte {
	out := make([]byte, 32)
	copy(out, b.key[:])
	return out
}

// Encrypt 使用 AES-256-GCM 算法加密明文字符串，返回 Base64 编码的密文（含随机 Nonce 前缀）。
func (b *Box) Encrypt(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	block, err := aes.NewCipher(b.key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt 解密由 Encrypt 生成的 Base64 密文，校验 GCM 完整性标签并返回原始明文。
func (b *Box) Decrypt(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(b.key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return "", errors.New("密文长度非法，无法提取 Nonce")
	}
	plain, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// MaskSecret 对密钥或密码做前端安全展示脱敏处理（如 sk-abcd****1234）。
func MaskSecret(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 10 {
		if len(s) <= 2 {
			return "****"
		}
		return s[:2] + "****"
	}
	return s[:7] + "****" + s[len(s)-4:]
}
