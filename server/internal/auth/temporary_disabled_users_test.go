package auth

import "testing"

func TestDisabledUsersRequireExplicitConfig(t *testing.T) {
	t.Setenv("MULTICA_DISABLED_USER_IDS", "")
	t.Setenv("MULTICA_DISABLED_USER_EMAILS", "")
	if IsTemporarilyDisabledUser("member", "member@example.org") {
		t.Fatal("empty lists must not disable any member")
	}
	t.Setenv("MULTICA_DISABLED_USER_IDS", "first, member ,")
	t.Setenv("MULTICA_DISABLED_USER_EMAILS", " ,other@example.org, Person@example.org")
	if !IsTemporarilyDisabledUser("member", "") || !IsTemporarilyDisabledUser("", " person@EXAMPLE.ORG ") {
		t.Fatal("expected exact matches after trimming and case folding")
	}
	if IsTemporarilyDisabledUser("", "") || IsTemporarilyDisabledUser("mem", "son@example.org") {
		t.Fatal("empty or partial matches must not disable a member")
	}
}
