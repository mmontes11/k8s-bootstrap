package remotecopy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDialFailsWithoutKnownHosts asserts the host key verification error when
// the home directory has no known_hosts file.
func TestDialFailsWithoutKnownHosts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "")

	_, err := Dial("127.0.0.1")
	if err == nil {
		t.Fatal("Dial() succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "host key verification failed") {
		t.Errorf("Dial() error = %v, want it to report the host key verification failure", err)
	}
	if !strings.Contains(err.Error(), "connecting to 127.0.0.1") {
		t.Errorf("Dial() error = %v, want it to name the target node", err)
	}
}

// TestDialFailsWithoutCredentials asserts the credentials error when the home
// directory has no identity files and no SSH agent is running. The known_hosts
// file exists so the host key check is not the failing step.
func TestDialFailsWithoutCredentials(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o755); err != nil {
		t.Fatalf("creating .ssh directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "known_hosts"), nil, 0o644); err != nil {
		t.Fatalf("writing known_hosts: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", "")

	_, err := Dial("127.0.0.1")
	if err == nil {
		t.Fatal("Dial() succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "no SSH credentials found") {
		t.Errorf("Dial() error = %v, want it to report the missing credentials", err)
	}
}
