package login

import (
	"errors"
	"testing"
)

func TestGeneratedNamesAreValid(t *testing.T) {
	for i := 0; i < 50; i++ {
		n, err := GenerateDisplayName()
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateDisplayName(n); err != nil {
			t.Fatalf("generated %q is invalid: %v", n, err)
		}
	}
}

func TestValidateDisplayName(t *testing.T) {
	valid := []string{"Ace", "Pilot 4821", "red_fox-99", "abcdefghijklmnop"}
	for _, n := range valid {
		if err := ValidateDisplayName(n); err != nil {
			t.Errorf("%q rejected: %v", n, err)
		}
	}
	invalid := []string{"ab", "abcdefghijklmnopq", " lead", "trail ", "bad!", "émile", "Ad min", "the_official", "SUPPORT"}
	for _, n := range invalid {
		if err := ValidateDisplayName(n); !errors.Is(err, ErrInvalidDisplayName) {
			t.Errorf("%q accepted or wrong error: %v", n, err)
		}
	}
}
