package wired

import (
	"encoding/hex"
	"strings"
	"testing"
)

func unhex(s string) []byte { b, _ := hex.DecodeString(s); return b }

// RFC 2759, section 9.2.
func TestMSCHAPv2Vectors(t *testing.T) {
	auth := unhex("5B5D7C7D7B3F2F3E3C2C602132262628")
	peer := unhex("21402324255E262A28295F2B3A337C7E")
	if got := hex.EncodeToString(challengeHash(peer, auth, "User")); got != "d02e4386bce91226" {
		t.Error("challenge hash", got)
	}
	if h := passwordHash("clientPass"); hex.EncodeToString(h[:]) != "44ebba8d5312b8d611474411f56989ae" {
		t.Error("password hash", hex.EncodeToString(h[:]))
	}
	nt := ntResponse(auth, peer, `DOMAIN\User`, "clientPass")
	if got := strings.ToUpper(hex.EncodeToString(nt)); got != "82309ECD8D708B5EA08FAA3981CD83544233114A3D85D6DF" {
		t.Error("NT response", got)
	}
	if got := authenticatorResponse(auth, peer, nt, "User", "clientPass"); got != "S=407A5589115FD0D6209F510FE9C04566932CDA56" {
		t.Error("authenticator response", got)
	}
}
