package workbench

import (
	"os/exec"
	"strings"
	"testing"
)

func TestMacOSExtensionProbeSyntaxAndFallback(t *testing.T) {
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("perl not installed in PATH")
	}
	out, err := exec.Command("perl", "-c", "macos_extension_probe.pl").CombinedOutput()
	if err != nil {
		t.Fatalf("perl -c macos_extension_probe.pl failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "syntax OK") {
		t.Fatalf("unexpected perl -c output: %s", out)
	}
	for _, needle := range []string{"Errno qw(EPERM)", "need_local", "local,"} {
		if !strings.Contains(macOSProbeFSKit, needle) {
			t.Fatalf("expected embedded macos_extension_probe.pl to contain %q", needle)
		}
	}
}
