package user_test

import (
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
)

func TestExpiryDate(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"2027/1/5":   "2027-01-05",
		"2031/12/31": "2031-12-31",
		"normal":     "",
		"now":        "",
		"2027-01-05": "",
		"2027/2/30":  "",
		"2027/1":     "",
		"x/1/5":      "",
	}

	for in, want := range cases {
		if got := user.ExpiryDate(in); got != want {
			t.Errorf("ExpiryDate(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestExpiredValue(t *testing.T) {
	t.Parallel()

	if got, err := user.ExpiredValue("2027-01-05"); err != nil || got != "2027/1/5" {
		t.Errorf("ExpiredValue = %q, %v", got, err)
	}

	if _, err := user.ExpiredValue("2027/1/5"); err == nil {
		t.Error("ExpiredValue accepted DSM's own form")
	}
}
