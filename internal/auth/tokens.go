package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// GenerateToken returns a 256-bit cryptographically random URL-safe token.
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken returns the lowercase hex SHA-256 hash of a raw token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ConstantTimeEqual compares two strings in constant time.
func ConstantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// BuildPairingURI constructs a kitchensync://pair URI for QR codes or manual entry.
func BuildPairingURI(serverURL, token string) string {
	u := url.URL{
		Scheme: "kitchensync",
		Host:   "pair",
	}
	q := u.Query()
	q.Set("url", strings.TrimRight(serverURL, "/"))
	q.Set("token", token)
	u.RawQuery = q.Encode()
	return u.String()
}

// ParsePairingURI extracts the server URL and pairing token from a kitchensync://pair URI.
func ParsePairingURI(raw string) (serverURL, token string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", fmt.Errorf("invalid pairing URI: %w", err)
	}
	if u.Scheme != "kitchensync" || u.Host != "pair" {
		return "", "", errors.New("pairing URI must start with kitchensync://pair")
	}
	q := u.Query()
	serverURL = strings.TrimRight(strings.TrimSpace(q.Get("url")), "/")
	token = strings.TrimSpace(q.Get("token"))
	if serverURL == "" {
		return "", "", errors.New("pairing URI missing url parameter")
	}
	parsedServer, err := url.Parse(serverURL)
	if err != nil || (parsedServer.Scheme != "http" && parsedServer.Scheme != "https") || parsedServer.Host == "" {
		return "", "", errors.New("pairing URI url must be a valid http or https URL")
	}
	if token == "" {
		return "", "", errors.New("pairing URI missing token parameter")
	}
	return serverURL, token, nil
}
