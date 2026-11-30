package auth

import (
	"encoding/json"
	"errors"
)

var errMissingSessionField = errors.New("session cookie is missing id or sv")

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// UnmarshalSession parses a decrypted cookie payload. The frozen version also
// accepted old cookies that carried the password digest; those are rejected
// because id, sv and userName are required (resolveSessionUser).
func UnmarshalSession(raw []byte) (SessionUser, error) {
	var user SessionUser
	if err := json.Unmarshal(raw, &user); err != nil {
		return user, err
	}
	if user.ID == 0 || user.SV == "" {
		return user, errMissingSessionField
	}
	return user, nil
}
