package ghattach

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// osKeys asks the desktop keyring for the safe-storage password: GNOME
// Secret Service through secret-tool, then KWallet through kwallet-query.
// The empty password covers profiles started with --password-store=basic.
func osKeys(browser string) [][]byte {
	s := safeStorage[browser]
	var keys [][]byte
	try := func(name string, args ...string) {
		if _, err := exec.LookPath(name); err != nil {
			return
		}
		out, err := runQuiet(name, args...)
		if pw := strings.TrimRight(out, "\r\n"); err == nil && pw != "" {
			keys = append(keys, linuxKey(pw))
		}
	}
	try("secret-tool", "lookup", "application", s.app)
	for _, w := range []string{"kdewallet", "kwallet"} {
		try("kwallet-query", "-r", s.name+" Safe Storage", "-f", s.name+" Keys", w)
	}
	return append(keys, linuxKey(""))
}

// runQuiet runs a keyring helper with a short deadline; its output is a
// secret and is never logged.
func runQuiet(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}
