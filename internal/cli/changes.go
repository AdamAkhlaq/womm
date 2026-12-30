package cli

import (
	"encoding/base64"
	"unicode/utf8"

	"github.com/AdamAkhlaq/womm/internal/cleancopy"
)

// mostChanges is how many changes of one comparison the object has. The summary shows
// as many.
const mostChanges = 10

func (o *object) addChanges(when string, changes []cleancopy.Change) {
	shown := changes[:min(len(changes), mostChanges)]
	o.ChangesOmitted += len(changes) - len(shown)

	for _, each := range shown {
		made := change{Change: string(each.Kind), When: when, Text: each.String()}

		if utf8.ValidString(each.Path) {
			made.Path = orNull(each.Path)
		} else {
			made.PathBase64 = new(base64.StdEncoding.EncodeToString([]byte(each.Path)))
		}

		o.Changes = append(o.Changes, made)
	}
}
