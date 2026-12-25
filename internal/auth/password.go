package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	defaultPBKDF2Iterations = 600000
	minPBKDF2Iterations     = 1000
	maxPBKDF2Iterations     = 2000000
	maxPasswordBytes        = 4096
)

type passwordSpec struct {
	algorithm  string
	digest     func() hash.Hash
	iterations int
	n          int
	r          int
	p          int
	salt       string
	derived    []byte
}

// HashPassword returns a Werkzeug-compatible PBKDF2-SHA256 hash. The encoded
// format is intentionally compatible with check_password_hash in Flask apps.
func HashPassword(password string) (string, error) {
	if len(password) < 12 || len(password) > maxPasswordBytes {
		return "", errors.New("password must be between 12 and 4096 bytes")
	}
	saltBytes := make([]byte, 18)
	if _, err := rand.Read(saltBytes); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}
	salt := encodeRawURL(saltBytes)
	derived := pbkdf2([]byte(password), []byte(salt), defaultPBKDF2Iterations, 32, sha256.New)
	return fmt.Sprintf("pbkdf2:sha256:%d$%s$%s", defaultPBKDF2Iterations, salt, hex.EncodeToString(derived)), nil
}

// ValidatePasswordHash checks whether an encoded Werkzeug-style password hash
// is supported and has safe work parameters before the HTTP server starts.
func ValidatePasswordHash(encoded string) error {
	_, err := parsePasswordHash(encoded)
	return err
}

// VerifyPasswordHash supports Werkzeug PBKDF2 and scrypt formats.
func VerifyPasswordHash(encoded, password string) bool {
	if len(password) > maxPasswordBytes {
		return false
	}
	spec, err := parsePasswordHash(encoded)
	if err != nil {
		return false
	}

	var candidate []byte
	switch spec.algorithm {
	case "pbkdf2":
		candidate = pbkdf2([]byte(password), []byte(spec.salt), spec.iterations, len(spec.derived), spec.digest)
	case "scrypt":
		candidate, err = scrypt.Key([]byte(password), []byte(spec.salt), spec.n, spec.r, spec.p, len(spec.derived))
		if err != nil {
			return false
		}
	default:
		return false
	}
	return len(candidate) == len(spec.derived) && subtle.ConstantTimeCompare(candidate, spec.derived) == 1
}

func parsePasswordHash(encoded string) (passwordSpec, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 3 || parts[1] == "" || parts[2] == "" {
		return passwordSpec{}, errors.New("password hash must use method$salt$hash format")
	}
	derived, err := hex.DecodeString(parts[2])
	if err != nil || len(derived) < 16 || len(derived) > 128 {
		return passwordSpec{}, errors.New("password hash contains an invalid derived key")
	}
	method := strings.Split(parts[0], ":")
	switch {
	case len(method) >= 2 && method[0] == "pbkdf2":
		if len(method) > 3 {
			return passwordSpec{}, errors.New("unsupported PBKDF2 hash parameters")
		}
		var digest func() hash.Hash
		switch method[1] {
		case "sha256":
			digest = sha256.New
		case "sha512":
			digest = sha512.New
		default:
			return passwordSpec{}, errors.New("unsupported PBKDF2 digest")
		}
		iterations := defaultPBKDF2Iterations
		if len(method) == 3 {
			iterations, err = strconv.Atoi(method[2])
			if err != nil || iterations < minPBKDF2Iterations || iterations > maxPBKDF2Iterations {
				return passwordSpec{}, errors.New("PBKDF2 iteration count is outside the allowed range")
			}
		}
		return passwordSpec{
			algorithm: "pbkdf2", digest: digest, iterations: iterations,
			salt: parts[1], derived: derived,
		}, nil
	case len(method) == 4 && method[0] == "scrypt":
		n, nErr := strconv.Atoi(method[1])
		r, rErr := strconv.Atoi(method[2])
		p, pErr := strconv.Atoi(method[3])
		if nErr != nil || rErr != nil || pErr != nil || n < 2 || n&(n-1) != 0 ||
			n > 1<<20 || r < 1 || r > 32 || p < 1 || p > 16 {
			return passwordSpec{}, errors.New("scrypt parameters are invalid")
		}
		// Bound scrypt's main memory allocation to 256 MiB.
		memoryBytes := uint64(128) * uint64(n) * uint64(r)
		if memoryBytes > 256<<20 || memoryBytes*uint64(p) > 1<<30 {
			return passwordSpec{}, errors.New("scrypt parameters require too much memory")
		}
		return passwordSpec{
			algorithm: "scrypt", n: n, r: r, p: p,
			salt: parts[1], derived: derived,
		}, nil
	default:
		return passwordSpec{}, errors.New("unsupported password hash method")
	}
}

func pbkdf2(password, salt []byte, iterations, keyLength int, newHash func() hash.Hash) []byte {
	prototype := newHash()
	hashLength := prototype.Size()
	blocks := (keyLength + hashLength - 1) / hashLength
	result := make([]byte, 0, blocks*hashLength)
	var counter [4]byte
	for block := 1; block <= blocks; block++ {
		counter[0] = byte(block >> 24)
		counter[1] = byte(block >> 16)
		counter[2] = byte(block >> 8)
		counter[3] = byte(block)
		mac := hmac.New(newHash, password)
		_, _ = mac.Write(salt)
		_, _ = mac.Write(counter[:])
		u := mac.Sum(nil)
		accumulator := append([]byte(nil), u...)
		for i := 1; i < iterations; i++ {
			mac = hmac.New(newHash, password)
			_, _ = mac.Write(u)
			u = mac.Sum(nil)
			for j := range accumulator {
				accumulator[j] ^= u[j]
			}
		}
		result = append(result, accumulator...)
	}
	return result[:keyLength]
}
