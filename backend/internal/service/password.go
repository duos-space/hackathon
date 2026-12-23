package service

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"strings"
)

func ValidCredentials(login, password string) bool {
	return strings.TrimSpace(login) != "" && len(login) <= 1024 && password != "" && len(password) <= 1024
}

// Версия 1 - PBKDF2-HMAC-SHA256, 16 байт соли и 32 байта результата.
func PasswordHash(password string) ([]byte, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if err != nil {
		return nil, err
	}
	return append(append([]byte{1}, salt...), key...), nil
}

func PasswordMatches(hash []byte, password string) bool {
	valid := len(hash) == 49 && hash[0] == 1
	if !valid {
		hash = make([]byte, 49)
	}
	key, err := pbkdf2.Key(sha256.New, password, hash[1:17], 600000, 32)
	return err == nil && subtle.ConstantTimeCompare(key, hash[17:]) == 1 && valid
}
