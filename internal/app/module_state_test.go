package app

import (
	"strings"
	"testing"

	"evesynapse/internal/app/module"
	"evesynapse/internal/esi"
)

func TestModuleLocked(t *testing.T) {
	mail, _ := moduleByID("mail")
	for _, c := range []struct {
		name    string
		granted string
		want    bool
	}{
		{"none", "", true},
		{"send missing", "esi-mail.read_mail.v1 " + module.MailOrganizeScope, true},
		{"all", "esi-mail.read_mail.v1 " + module.MailSendScope + " " + module.MailOrganizeScope, false},
	} {
		if got := mail.locked(scopeSet(c.granted)); got != c.want {
			t.Errorf("%s: locked = %v, want %v", c.name, got, c.want)
		}
	}
	// Its scopes are all extras, so the module itself is never locked.
	if corp, _ := moduleByID("corpdata"); corp.locked(nil) {
		t.Error("a module with only optional scopes is locked")
	}
}

func TestRelinkScopesKeepsExistingGrants(t *testing.T) {
	mail, _ := moduleByID("mail")
	got := relinkScopes("esi-skills.read_skills.v1 esi-mail.read_mail.v1", mail)
	want := []string{"esi-skills.read_skills.v1", "esi-mail.read_mail.v1", module.MailOrganizeScope, module.MailSendScope}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("relinkScopes = %v, want %v", got, want)
	}
	if again := relinkScopes(strings.Join(got, " "), mail); len(again) != len(got) {
		t.Errorf("relinkScopes is not idempotent: %v then %v", got, again)
	}
}

func TestRelinkURL(t *testing.T) {
	if got, want := relinkURL("mail", 42), "/auth/eve?character=42&module=mail"; got != want {
		t.Errorf("relinkURL = %q, want %q", got, want)
	}
}

func TestKindLockedOut(t *testing.T) {
	const walletScope = "esi-wallet.read_character_wallet.v1"
	if !kindLockedOut(scopeSet(""), esi.SnapWallet) {
		t.Error("wallet kind should be locked out with no grants")
	}
	if kindLockedOut(scopeSet(walletScope), esi.SnapWallet) {
		t.Error("wallet kind must not be locked out once its scope is granted")
	}
	// Skills has two required scopes; one granted keeps every skills
	// kind fetchable, since the manifest does not map scope to kind.
	if kindLockedOut(scopeSet("esi-skills.read_skills.v1"), esi.SnapSkillqueue) {
		t.Error("a partly granted module must not be locked out")
	}
	// The profile belongs to no module and is always fetched.
	if kindLockedOut(scopeSet(""), esi.SnapProfile) {
		t.Error("an unowned kind must never be locked out")
	}
}

func TestEveryCoreKindIsFetchedWithFullGrant(t *testing.T) {
	granted := scopeSet(strings.Join(eveScopes, " "))
	for _, kind := range coreSnapshotKinds {
		if kindLockedOut(granted, kind) {
			t.Errorf("core kind %q is locked out with every scope granted", kind)
		}
	}
}
