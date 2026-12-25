package ispfuncs

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
)

// MinPassword is the shortest password the panel sets for an account, a reseller, a
// mailbox, an FTP user or a database user (the panel's own pages ask for as much). Signing
// in is never refused for it: passwords set before keep working.
const MinPassword = 8

// weakPassword refuses a password that is too short or is one of the names it guards
// (mailboxes and FTP users are what botnets guess first).
func weakPassword(field, pw string, names ...string) error {
	if utf8.RuneCountInString(pw) < MinPassword {
		return ispmgr.ErrValueAs(field, "Password", "", fmt.Sprintf("At least %d characters.", MinPassword))
	}
	for _, n := range names {
		if n != "" && strings.EqualFold(pw, n) {
			return ispmgr.ErrValueAs(field, "Password", "", "It must not be the name.")
		}
	}
	return nil
}
