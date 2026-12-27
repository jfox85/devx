package update

import (
	"testing"
)

func TestDetectInstallMethod(t *testing.T) {
	// Note: This test is limited as it depends on the actual installation
	// In a real test environment, we'd mock os.Executable and os.Readlink
	method := DetectInstallMethod()

	// Should return a valid method
	validMethods := map[InstallMethod]bool{
		InstallMethodHomebrew:  true,
		InstallMethodGoInstall: true,
		InstallMethodManual:    true,
		InstallMethodUnknown:   true,
	}

	if !validMethods[method] {
		t.Errorf("DetectInstallMethod returned invalid method: %v", method)
	}
}

func TestCanSelfUpdate(t *testing.T) {
	for method, want := range map[InstallMethod]bool{
		InstallMethodHomebrew:  false,
		InstallMethodGoInstall: true,
		InstallMethodManual:    true,
		InstallMethodUnknown:   true,
	} {
		if got := method.canSelfUpdate(); got != want {
			t.Errorf("%s: canSelfUpdate() = %t, want %t", method, got, want)
		}
	}
}

func TestGetUpdateInstructions(t *testing.T) {
	instructions := GetUpdateInstructions()

	if instructions == "" {
		t.Error("GetUpdateInstructions returned empty string")
	}

	// Should contain some helpful text
	if len(instructions) < 10 {
		t.Errorf("GetUpdateInstructions returned too short message: %s", instructions)
	}
}
