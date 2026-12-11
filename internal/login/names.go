package login

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"
)

var nameWords = []string{"Pilot", "Driver", "Racer", "Rider", "Scout", "Ranger", "Rover", "Spark"}

// blockedNameWords holds words a display name may not contain, compared
// case-insensitively with spaces, '-' and '_' removed. It starts with names
// that could impersonate the service; an abuse word list is still to be added.
var blockedNameWords = []string{"admin", "moderator", "official", "support", "staff", "system"}

// GenerateDisplayName returns a name such as "Pilot 4821".
func GenerateDisplayName() (string, error) {
	w, err := rand.Int(rand.Reader, big.NewInt(int64(len(nameWords))))
	if err != nil {
		return "", err
	}
	n, err := rand.Int(rand.Reader, big.NewInt(9000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %d", nameWords[w.Int64()], 1000+n.Int64()), nil
}

// ValidateDisplayName checks the display-name rules: 3–16 characters of ASCII
// letters, digits, spaces, '-' and '_', with no leading or trailing space,
// and no blocked words.
func ValidateDisplayName(name string) error {
	if len(name) < 3 || len(name) > 16 {
		return fmt.Errorf("%w: must be 3 to 16 characters", ErrInvalidDisplayName)
	}
	if name[0] == ' ' || name[len(name)-1] == ' ' {
		return fmt.Errorf("%w: must not start or end with a space", ErrInvalidDisplayName)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAllowed := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == ' ' || c == '-' || c == '_'
		if !isAllowed {
			return fmt.Errorf("%w: only letters, digits, spaces, '-' and '_' are allowed", ErrInvalidDisplayName)
		}
	}
	squashed := strings.NewReplacer(" ", "", "-", "", "_", "").Replace(strings.ToLower(name))
	for _, w := range blockedNameWords {
		if strings.Contains(squashed, w) {
			return fmt.Errorf("%w: not allowed", ErrInvalidDisplayName)
		}
	}
	return nil
}
