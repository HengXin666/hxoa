package ghattach

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	crypt32           = syscall.NewLazyDLL("crypt32.dll")
	kernel32          = syscall.NewLazyDLL("kernel32.dll")
	procUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree     = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	n    uint32
	data *byte
}

// dpapiDecrypt undoes CryptProtectData for the current Windows user.
func dpapiDecrypt(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("空数据")
	}
	in := dataBlob{n: uint32(len(b)), data: &b[0]}
	var out dataBlob
	r, _, err := procUnprotectData.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, err
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	return append([]byte(nil), unsafe.Slice(out.data, out.n)...), nil
}

// decryptWindows opens a cookie value: v10/v11 with the AES-GCM key kept
// DPAPI-wrapped in "Local State", older values with DPAPI directly.
func decryptWindows(s Store, enc []byte) ([]byte, error) {
	if len(enc) < 3 || (string(enc[:3]) != "v10" && string(enc[:3]) != "v11") {
		return dpapiDecrypt(enc)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(s.Profile), "Local State"))
	if err != nil {
		return nil, err
	}
	var ls struct {
		OSCrypt struct {
			Key string `json:"encrypted_key"`
		} `json:"os_crypt"`
	}
	if err := json.Unmarshal(raw, &ls); err != nil {
		return nil, err
	}
	k, err := base64.StdEncoding.DecodeString(ls.OSCrypt.Key)
	if err != nil || len(k) < 5 || string(k[:5]) != "DPAPI" {
		return nil, errors.New("Local State 里没有 DPAPI 密钥")
	}
	key, err := dpapiDecrypt(k[5:])
	if err != nil {
		return nil, err
	}
	return gcmDecrypt(key, enc)
}
