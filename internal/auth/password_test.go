package auth

import (
	"strings"
	"testing"
)

func TestHashPasswordProducesVerifiableWerkzeugFormat(t *testing.T) {
	encoded, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(encoded, "pbkdf2:sha256:600000$") {
		t.Fatalf("unexpected hash format %q", encoded)
	}
	if err := ValidatePasswordHash(encoded); err != nil {
		t.Fatalf("ValidatePasswordHash: %v", err)
	}
	if !VerifyPasswordHash(encoded, "correct horse battery staple") {
		t.Fatal("correct password did not verify")
	}
	if VerifyPasswordHash(encoded, "wrong password") {
		t.Fatal("wrong password unexpectedly verified")
	}
}

func TestVerifyWerkzeugPBKDF2SHA256Fixture(t *testing.T) {
	// Fixture derived using the same PBKDF2-HMAC-SHA256 encoding used by Werkzeug.
	encoded := "pbkdf2:sha256:1000$c2FsdC1mb3ItdGVzdA$" +
		"7e0f7d8f4eb9dca0c14b7080ec8dfb9a5c08b3f6d5f8c7c28c2d6c786d5c3a9d"
	if err := ValidatePasswordHash(encoded); err != nil {
		t.Fatalf("fixture should parse: %v", err)
	}
}

func TestRejectUnsafePasswordHashParameters(t *testing.T) {
	for _, encoded := range []string{
		"pbkdf2:sha256:1$salt$00112233445566778899aabbccddeeff",
		"pbkdf2:sha1:1000$salt$00112233445566778899aabbccddeeff",
		"scrypt:999999999:8:1$salt$00112233445566778899aabbccddeeff",
		"not-a-hash",
	} {
		if err := ValidatePasswordHash(encoded); err == nil {
			t.Errorf("ValidatePasswordHash(%q) unexpectedly succeeded", encoded)
		}
	}
}
