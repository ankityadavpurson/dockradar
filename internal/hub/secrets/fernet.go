package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"time"
)

// Fernet (https://github.com/fernet/spec) is what DockRadar v13 used for
// "enc:v1:" values. The hub only needs to *read* those tokens (new values
// are written as enc:v2), so this is a small spec implementation rather
// than a dependency. Encryption is kept for tests and the v13 importer's
// fixtures.

const (
	fernetVersion  = 0x80
	fernetOverhead = 1 + 8 + aes.BlockSize + sha256.Size // version, timestamp, IV, HMAC
)

var errFernetToken = errors.New("invalid fernet token")

// parseFernetKey decodes a Fernet key: url-safe base64 of 32 bytes. Like
// Python's urlsafe_b64decode it also accepts the standard alphabet.
func parseFernetKey(s string) ([]byte, error) {
	s = strings.NewReplacer("+", "-", "/", "_").Replace(strings.TrimSpace(s))
	key, err := base64.URLEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("fernet key must be 32 bytes")
	}
	return key, nil
}

func fernetDecrypt(key []byte, token string) ([]byte, error) {
	data, err := base64.URLEncoding.DecodeString(token)
	if err != nil {
		if data, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(token, "=")); err != nil {
			return nil, errFernetToken
		}
	}
	if len(data) < fernetOverhead+aes.BlockSize || data[0] != fernetVersion ||
		(len(data)-fernetOverhead)%aes.BlockSize != 0 {
		return nil, errFernetToken
	}
	signed, sum := data[:len(data)-sha256.Size], data[len(data)-sha256.Size:]
	mac := hmac.New(sha256.New, key[:16])
	mac.Write(signed)
	if !hmac.Equal(mac.Sum(nil), sum) {
		return nil, errFernetToken
	}
	block, err := aes.NewCipher(key[16:])
	if err != nil {
		return nil, err
	}
	iv := signed[9 : 9+aes.BlockSize]
	ct := append([]byte(nil), signed[9+aes.BlockSize:]...)
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(ct, ct)
	pad := int(ct[len(ct)-1])
	if pad == 0 || pad > aes.BlockSize || pad > len(ct) {
		return nil, errFernetToken
	}
	for _, b := range ct[len(ct)-pad:] {
		if int(b) != pad {
			return nil, errFernetToken
		}
	}
	return ct[:len(ct)-pad], nil
}

func fernetEncrypt(key, plaintext []byte, now time.Time) (string, error) {
	block, err := aes.NewCipher(key[16:])
	if err != nil {
		return "", err
	}
	pad := aes.BlockSize - len(plaintext)%aes.BlockSize
	body := make([]byte, len(plaintext)+pad)
	copy(body, plaintext)
	for i := len(plaintext); i < len(body); i++ {
		body[i] = byte(pad)
	}
	out := make([]byte, 1+8+aes.BlockSize, fernetOverhead+len(body))
	out[0] = fernetVersion
	binary.BigEndian.PutUint64(out[1:9], uint64(now.Unix()))
	if _, err := rand.Read(out[9 : 9+aes.BlockSize]); err != nil {
		return "", err
	}
	cipher.NewCBCEncrypter(block, out[9:9+aes.BlockSize]).CryptBlocks(body, body)
	out = append(out, body...)
	mac := hmac.New(sha256.New, key[:16])
	mac.Write(out)
	out = mac.Sum(out)
	return base64.URLEncoding.EncodeToString(out), nil
}
