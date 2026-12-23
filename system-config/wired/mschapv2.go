package wired

import (
	"crypto/des"
	"crypto/sha1"
	"encoding/hex"
	"strings"
	"unicode/utf16"

	md4 "goframework.io/cryptography-hash-md4"
)

// MSCHAPv2 (RFC 2759): what PEAP and TTLS servers ask a password with. Its MD4 and DES
// are weak; inside the TLS tunnel they are what every company server speaks.

// passwordHash is MD4 of the password in UTF-16, little end first.
func passwordHash(password string) [16]byte {
	units := utf16.Encode([]rune(password))
	b := make([]byte, 2*len(units))
	for i, u := range units {
		b[2*i], b[2*i+1] = byte(u), byte(u>>8)
	}
	return md4.Sum(b)
}

// userName is the name without its domain, as the challenge hash takes it.
func userName(identity string) string {
	if _, user, ok := strings.Cut(identity, `\`); ok {
		return user
	}
	return identity
}

func challengeHash(peer, auth []byte, user string) []byte {
	h := sha1.New()
	h.Write(peer)
	h.Write(auth)
	h.Write([]byte(user))
	return h.Sum(nil)[:8]
}

// desKey spreads 7 bytes over the 8 of a DES key.
func desKey(k []byte) []byte {
	out := make([]byte, 8)
	out[0] = k[0]
	for i := 1; i < 7; i++ {
		out[i] = k[i-1]<<(8-i) | k[i]>>i
	}
	out[7] = k[6] << 1
	for i := range out {
		out[i] &^= 1 // parity is not looked at
	}
	return out
}

func challengeResponse(challenge []byte, hash [16]byte) []byte {
	key := make([]byte, 21)
	copy(key, hash[:])
	out := make([]byte, 24)
	for i := range 3 {
		block, _ := des.NewCipher(desKey(key[7*i : 7*i+7]))
		block.Encrypt(out[8*i:], challenge)
	}
	return out
}

// ntResponse is the 24 bytes that prove the password.
func ntResponse(authChallenge, peerChallenge []byte, identity, password string) []byte {
	return challengeResponse(challengeHash(peerChallenge, authChallenge, userName(identity)), passwordHash(password))
}

var (
	magic1 = []byte("Magic server to client signing constant")
	magic2 = []byte("Pad to make it do more than one iteration")
)

// authenticatorResponse is what the server must answer ("S=" and 40 hex digits), to
// prove that it knows the password too.
func authenticatorResponse(authChallenge, peerChallenge, nt []byte, identity, password string) string {
	ph := passwordHash(password)
	hh := md4.Sum(ph[:])
	h := sha1.New()
	h.Write(hh[:])
	h.Write(nt)
	h.Write(magic1)
	digest := h.Sum(nil)
	h = sha1.New()
	h.Write(digest)
	h.Write(challengeHash(peerChallenge, authChallenge, userName(identity)))
	h.Write(magic2)
	return "S=" + strings.ToUpper(hex.EncodeToString(h.Sum(nil)))
}
