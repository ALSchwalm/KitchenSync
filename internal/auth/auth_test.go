package auth

import "testing"

func TestTokenAndPairingURI(t *testing.T) {
	tok, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	if len(tok) < 40 {
		t.Fatalf("expected high-entropy token, got len=%d", len(tok))
	}
	h1 := HashToken(tok)
	h2 := HashToken(tok)
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("unexpected hash: %q vs %q", h1, h2)
	}

	uri := BuildPairingURI("https://sync.example.com/", tok)
	gotURL, gotTok, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("ParsePairingURI(%q): %v", uri, err)
	}
	if gotURL != "https://sync.example.com" {
		t.Fatalf("expected https://sync.example.com, got %q", gotURL)
	}
	if gotTok != tok {
		t.Fatalf("token mismatch")
	}

	if _, _, err := ParsePairingURI("http://sync.example.com"); err == nil {
		t.Fatal("expected error for non-kitchensync URI")
	}
}

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("super-secret-pass")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !VerifyPassword("super-secret-pass", hash) {
		t.Fatal("expected valid password to verify")
	}
	if VerifyPassword("wrong-password", hash) {
		t.Fatal("expected wrong password to fail verification")
	}
}
