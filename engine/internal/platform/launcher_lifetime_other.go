//go:build !darwin

package platform

import "os"

func OpenLauncherLifetime() (*os.File, error) {
	return nil, nil
}
