package auth

import (
	"encoding/hex"
	"strings"
	"testing"

	"golang.org/x/crypto/scrypt"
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
	encoded := "pbkdf2:sha256:1000$c2FsdC1mb3ItdGVzdA$" +
		"ea2a46a40bae1934b62177e39d7ed83612f46b20d01b0e4c4552fc0fee95455e"
	if err := ValidatePasswordHash(encoded); err != nil {
		t.Fatalf("fixture should parse: %v", err)
	}
	if !VerifyPasswordHash(encoded, "correct password") {
		t.Fatal("Werkzeug-compatible PBKDF2 fixture did not verify")
	}
}

func TestVerifyWerkzeugScryptFixture(t *testing.T) {
	const password = "scrypt fixture password"
	const salt = "test-salt"
	derived, err := scrypt.Key([]byte(password), []byte(salt), 1<<14, 8, 1, 64)
	if err != nil {
		t.Fatal(err)
	}
	encoded := "scrypt:16384:8:1$" + salt + "$" + hex.EncodeToString(derived)
	if err := ValidatePasswordHash(encoded); err != nil {
		t.Fatalf("scrypt hash should parse: %v", err)
	}
	if !VerifyPasswordHash(encoded, password) {
		t.Fatal("valid scrypt hash did not verify")
	}
	if VerifyPasswordHash(encoded, "wrong password") {
		t.Fatal("wrong scrypt password unexpectedly verified")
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
