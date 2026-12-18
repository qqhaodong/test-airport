//go:build windows

package settings

import (
	"os"
	"path/filepath"
)

func defaultMihomoPath() string {
	if base, err := os.UserConfigDir(); err == nil && filepath.IsAbs(base) {
		return filepath.Join(base, "IPCheck", "bin", "mihomo.exe")
	}
	path, _ := filepath.Abs("mihomo.exe")
	return path
}
