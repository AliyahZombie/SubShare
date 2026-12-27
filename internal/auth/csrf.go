package auth

import "crypto/subtle"

func CSRFMatches(raw, hash string) bool {
	if !ValidToken(raw) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(Hash(raw)), []byte(hash)) == 1
}
