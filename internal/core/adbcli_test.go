package core

import "testing"

func TestIsADBSubcommandKnowsTheCommonOnes(t *testing.T) {
	for _, word := range []string{"shell", "pull", "push", "install", "logcat", "devices", "connect", "disconnect", "reboot", "exec-out"} {
		if !IsADBSubcommand(word) {
			t.Fatalf("IsADBSubcommand(%q) = false, want true", word)
		}
	}
	for _, word := range []string{"", "curl", "ls", "pul", "cat"} {
		if IsADBSubcommand(word) {
			t.Fatalf("IsADBSubcommand(%q) = true, want false", word)
		}
	}
}
