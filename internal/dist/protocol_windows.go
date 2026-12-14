//go:build windows

package dist

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// RegisterProtocolHandler registers comiple:// under HKCU\Software\Classes so
// OAuth deep links work for both portable and installed builds without admin rights.
func RegisterProtocolHandler() {
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return
	}
	// Skip ephemeral binaries created by `go run .`
	if strings.Contains(strings.ToLower(exePath), "go-build") {
		return
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\comiple`, registry.SET_VALUE)
	if err != nil {
		return
	}
	_ = k.SetStringValue("", "URL:com\u03c0le Editor Protocol")
	_ = k.SetStringValue("URL Protocol", "")
	_ = k.Close()

	if iconKey, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\comiple\DefaultIcon`, registry.SET_VALUE); err == nil {
		_ = iconKey.SetStringValue("", fmt.Sprintf(`"%s",0`, exePath))
		_ = iconKey.Close()
	}

	if cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\comiple\shell\open\command`, registry.SET_VALUE); err == nil {
		_ = cmdKey.SetStringValue("", fmt.Sprintf(`"%s" "%%1"`, exePath))
		_ = cmdKey.Close()
	}
}
