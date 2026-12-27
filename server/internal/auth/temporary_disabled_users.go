package auth

import (
	"errors"
	"os"
	"strings"
)

const TemporarilyDisabledUserError = "account disabled"

var ErrTemporarilyDisabledUser = errors.New(TemporarilyDisabledUserError)

// Emergency restrictions belong to the operator. All authentication
// transports use the same comparison, including existing session checks.
func listed(key, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	for item := range strings.SplitSeq(os.Getenv(key), ",") {
		if strings.EqualFold(strings.TrimSpace(item), value) {
			return true
		}
	}
	return false
}

func IsTemporarilyDisabledUser(userID, email string) bool {
	return IsTemporarilyDisabledUserID(userID) || IsTemporarilyDisabledUserEmail(email)
}

func IsTemporarilyDisabledUserID(userID string) bool {
	return listed("MULTICA_DISABLED_USER_IDS", userID)
}

func IsTemporarilyDisabledUserEmail(email string) bool {
	return listed("MULTICA_DISABLED_USER_EMAILS", email)
}
