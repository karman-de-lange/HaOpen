package ewelink

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// lanKey is the AES-128 key for a stock eWeLink device. The device key from
// the account is not the AES key itself. The device uses its MD5 digest.
func lanKey(deviceKey string) []byte {
	sum := md5.Sum([]byte(deviceKey))
	return sum[:]
}

func encryptData(plain []byte, deviceKey string) (dataB64, ivB64 string, err error) {
	iv := make([]byte, aes.BlockSize)
	if _, err = rand.Read(iv); err != nil {
		return "", "", err
	}
	block, err := aes.NewCipher(lanKey(deviceKey))
	if err != nil {
		return "", "", err
	}
	padded := pkcs7Pad(plain, aes.BlockSize)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return base64.StdEncoding.EncodeToString(out), base64.StdEncoding.EncodeToString(iv), nil
}

func decryptData(dataB64, ivB64, deviceKey string) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return nil, err
	}
	iv, err := base64.StdEncoding.DecodeString(ivB64)
	if err != nil {
		return nil, err
	}
	if len(iv) != aes.BlockSize || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("bad lan ciphertext")
	}
	block, err := aes.NewCipher(lanKey(deviceKey))
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	return pkcs7Unpad(plain, aes.BlockSize)
}

func encryptJSON(v any, deviceKey string) (string, string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", "", err
	}
	return encryptData(b, deviceKey)
}

func pkcs7Pad(b []byte, block int) []byte {
	n := block - len(b)%block
	out := make([]byte, len(b)+n)
	copy(out, b)
	for i := len(b); i < len(out); i++ {
		out[i] = byte(n)
	}
	return out
}

func pkcs7Unpad(b []byte, block int) ([]byte, error) {
	if len(b) == 0 || len(b)%block != 0 {
		return nil, fmt.Errorf("bad pkcs7 length")
	}
	n := int(b[len(b)-1])
	if n == 0 || n > block || n > len(b) {
		return nil, fmt.Errorf("bad pkcs7 pad")
	}
	for _, c := range b[len(b)-n:] {
		if int(c) != n {
			return nil, fmt.Errorf("bad pkcs7 pad")
		}
	}
	return b[:len(b)-n], nil
}
