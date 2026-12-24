package process

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestBackgroundCommandCapturesOutputWithoutConsole(t *testing.T) {
	const probe = "COMPILE_TEST_CONSOLE_PROBE"
	if os.Getenv(probe) == "1" {
		getConsoleWindow := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")
		window, _, _ := getConsoleWindow.Call()
		if window != 0 {
			t.Fatal("background process has a console window")
		}
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := BackgroundCommand(t.Context(), executable, "-test.run=^TestBackgroundCommandCapturesOutputWithoutConsole$")
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatal("background process must request CREATE_NO_WINDOW")
	}
	cmd.Env = append(os.Environ(), probe+"=1")
	output, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(output)) != "PASS" {
		t.Fatalf("background process output %q, error %v", output, err)
	}
}

func TestBackgroundCommandRespectsCancellation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := BackgroundCommand(ctx, executable).Run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled background process returned %v, want context.Canceled", err)
	}
}
