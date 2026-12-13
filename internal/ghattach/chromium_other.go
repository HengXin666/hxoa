//go:build !linux && !darwin

package ghattach

// osKeys: no CBC keyring on this OS (Windows uses DPAPI, see decryptWindows).
func osKeys(string) [][]byte { return nil }
