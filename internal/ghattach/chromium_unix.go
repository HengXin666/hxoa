//go:build !windows

package ghattach

import "errors"

func decryptWindows(Store, []byte) ([]byte, error) { return nil, errors.New("只在 Windows 上用") }
