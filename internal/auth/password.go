package auth

import (
	"github.com/jamespig/james-burrow/internal/password"
)

// The dummy hash has the same parameters as newly registered credentials.
const dummyHash = "$argon2id$v=19$m=19456,t=2,p=1$MDEyMzQ1Njc4OWFiY2RlZg$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func verifyPassword(value, encoded string) bool { return password.Verify(value, encoded) }
