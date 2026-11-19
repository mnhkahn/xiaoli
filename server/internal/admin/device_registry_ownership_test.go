package admin

import (
	"path/filepath"
	"testing"
	"time"
)

func TestDevicePairingCannotTransferExistingPrivateDataToAnotherOwner(t *testing.T) {
	registry := newDeviceRegistry(filepath.Join(t.TempDir(), "devices.json"), time.Now)
	first, _, _ := registry.CreatePairing("first-owner")
	_, original, err := registry.Claim(first, "existing-phone", "phone", "android")
	if err != nil {
		t.Fatal(err)
	}
	second, _, _ := registry.CreatePairing("second-owner")
	if _, _, err = registry.Claim(second, "existing-phone", "phone", "android"); err == nil {
		t.Fatal("ownership transfer accepted")
	}
	if known, allowed := registry.Authorize("existing-phone", "Bearer "+original); !known || !allowed || !registry.Owns("first-owner", "existing-phone") {
		t.Fatal("original ownership or token changed")
	}
	if _, _, err = registry.Claim(second, "fresh-phone", "phone", "android"); err != nil {
		t.Fatal("rejected ownership attempt consumed pairing code", err)
	}
}
func TestDevicePairingPersistenceFailureKeepsOriginalCredential(t *testing.T) {
	registry := newDeviceRegistry(filepath.Join(t.TempDir(), "devices.json"), time.Now)
	first, _, _ := registry.CreatePairing("owner")
	_, original, err := registry.Claim(first, "same-phone", "phone", "android")
	if err != nil {
		t.Fatal(err)
	}
	path := registry.path
	registry.path = t.TempDir() // Writing a registry over a directory must fail.
	next, _, _ := registry.CreatePairing("owner")
	if _, _, err = registry.Claim(next, "same-phone", "phone", "android"); err == nil {
		t.Fatal("expected persistence failure")
	}
	if _, allowed := registry.Authorize("same-phone", "Bearer "+original); !allowed {
		t.Fatal("failed rotation revoked working token")
	}
	registry.path = path
	if _, replacement, err := registry.Claim(next, "same-phone", "phone", "android"); err != nil || replacement == original {
		t.Fatal("pairing could not be retried", err)
	}
}
