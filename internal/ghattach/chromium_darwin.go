package ghattach

import (
	"os/exec"
	"strings"
)

// osKeys reads the safe-storage password from the login Keychain; macOS may
// show an allow prompt the first time.
func osKeys(browser string) [][]byte {
	s := safeStorage[browser]
	out, err := exec.Command("security", "find-generic-password", "-w", "-s", s.name+" Safe Storage", "-a", s.name).Output()
	pw := strings.TrimRight(string(out), "\r\n")
	if err != nil || pw == "" {
		return nil
	}
	return [][]byte{macKey(pw)}
}
