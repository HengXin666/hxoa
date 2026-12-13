package ghattach

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"
)

// Chromium-family cookie values are encrypted with a per-OS key: a fixed or
// keyring password on Linux, the Keychain on macOS, DPAPI on Windows. The
// key lookup lives in chromium_<os>.go; the formats are decoded here.

// chromeEpochOffset is the seconds from 1601-01-01, the origin of Chromium's
// microsecond timestamps, to the Unix epoch.
const chromeEpochOffset = 11644473600

// safeStorage names each browser's keyring entry: the Linux/macOS service
// prefix and the Linux secret-tool application attribute.
var safeStorage = map[string]struct{ name, app string }{
	"chrome":   {"Chrome", "chrome"},
	"chromium": {"Chromium", "chromium"},
	"edge":     {"Microsoft Edge", "microsoft-edge"},
	"brave":    {"Brave", "brave"},
}

func readChromium(s Store) ([]Cookie, error) {
	db, err := openSQLite(s.File)
	if err != nil {
		return nil, err
	}
	rows, err := db.table("cookies")
	if err != nil {
		return nil, err
	}
	version := 0
	if meta, err := db.table("meta"); err == nil {
		for _, m := range meta {
			if m["key"] == "version" {
				version, _ = strconv.Atoi(fmt.Sprint(m["value"]))
			}
		}
	}
	dec := &chromiumDecrypter{store: s}
	var out []Cookie
	for _, r := range rows {
		host, _ := r["host_key"].(string)
		if !isGitHub(host) {
			continue
		}
		name, _ := r["name"].(string)
		value, _ := r["value"].(string)
		if enc, _ := r["encrypted_value"].([]byte); len(enc) > 0 {
			plain, err := dec.decrypt(enc)
			if err != nil {
				return nil, fmt.Errorf("解不开 %s 的 cookie (%s): %w", s.Browser, s.Profile, err)
			}
			if version >= 24 && len(plain) >= 32 { // value is prefixed with sha256(host)
				plain = plain[32:]
			}
			value = string(plain)
		}
		c := Cookie{Name: name, Value: value}
		if exp, ok := r["expires_utc"].(int64); ok && exp > 0 {
			c.Expires = time.Unix(exp/1e6-chromeEpochOffset, exp%1e6*1e3)
		}
		out = append(out, c)
	}
	return out, nil
}

// chromiumDecrypter fetches the OS key once per store, on first need.
type chromiumDecrypter struct {
	store Store
	keys  [][]byte // CBC keys to try (Linux, macOS) or the GCM key (Windows)
	err   error
	done  bool
}

func (d *chromiumDecrypter) decrypt(enc []byte) ([]byte, error) {
	if len(enc) > 3 && string(enc[:3]) == "v20" {
		return nil, errors.New("Chrome 127+ 的应用绑定加密 (v20) 只有浏览器自己能解; 改用 Firefox 登录 github.com, 或用 --browser 选别的浏览器")
	}
	if runtime.GOOS == "windows" {
		return decryptWindows(d.store, enc)
	}
	if len(enc) < 3 || (string(enc[:3]) != "v10" && string(enc[:3]) != "v11") {
		return nil, errors.New("不认识的加密格式")
	}
	if string(enc[:3]) == "v10" && runtime.GOOS == "linux" {
		return cbcDecrypt(linuxKey("peanuts"), enc[3:])
	}
	if !d.done {
		d.keys, d.err, d.done = osKeys(d.store.Browser), nil, true
		if len(d.keys) == 0 {
			d.err = errors.New("拿不到浏览器的密钥 (Linux 需要 secret-tool 或 kwallet-query 能读到 " +
				safeStorage[d.store.Browser].name + " Safe Storage, macOS 需要钥匙串允许访问)")
		}
	}
	if d.err != nil {
		return nil, d.err
	}
	for _, k := range d.keys {
		if p, err := cbcDecrypt(k, enc[3:]); err == nil {
			return p, nil
		}
	}
	return nil, errors.New("密钥不对, 解密失败")
}

// linuxKey and macKey derive the AES-128 key from the safe-storage password.
func linuxKey(password string) []byte {
	return pbkdf2SHA1([]byte(password), []byte("saltysalt"), 1, 16)
}
func macKey(password string) []byte {
	return pbkdf2SHA1([]byte(password), []byte("saltysalt"), 1003, 16)
}

func cbcDecrypt(key, ct []byte) ([]byte, error) {
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return nil, errors.New("密文长度不对")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	iv := []byte("                ")
	out := make([]byte, len(ct))
	cipher.NewCBCDecrypter(b, iv).CryptBlocks(out, ct)
	n := int(out[len(out)-1])
	if n == 0 || n > aes.BlockSize || n > len(out) {
		return nil, errors.New("填充不对")
	}
	for _, c := range out[len(out)-n:] {
		if int(c) != n {
			return nil, errors.New("填充不对")
		}
	}
	return out[:len(out)-n], nil
}

// gcmDecrypt opens Windows v10/v11 values: 12-byte nonce, then ciphertext+tag.
func gcmDecrypt(key, enc []byte) ([]byte, error) {
	if len(enc) < 3+12+16 {
		return nil, errors.New("密文太短")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	return g.Open(nil, enc[3:15], enc[15:], nil)
}

// pbkdf2SHA1 is RFC 8018 PBKDF2 with HMAC-SHA1.
func pbkdf2SHA1(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha1.New, password)
	var out []byte
	for block := uint32(1); len(out) < keyLen; block++ {
		prf.Reset()
		prf.Write(salt)
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], block)
		prf.Write(n[:])
		u := prf.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:keyLen]
}
