// Package exporting is where each app by license says what the Owner gets of its records in a
// file. Every kind and every table has a line, and so has every field and every column of one
// that is in: it is in, or it is left out and says why. Only what a line names gets into the file.
package exporting

import (
	"fmt"
	"maps"
	"sync"

	"github.com/MemQL/Engine/component/memql"
)

// Answer is what one app says. An app that stores nothing says that in Nothing.
type Answer struct {
	Kinds, Tables map[string]Line
	Nothing       string
}

// Line is about one kind or one table.
type Line struct {
	// Out is why nothing of it is in the file. The rest is empty then.
	Out string
	// Personal is that a record of it can be one person's own, so that nobody else gets it.
	Personal bool
	// In is what is in the file, in this order. The id of a record is a field like any other.
	In []string
	// Left is each field that is left out, and why.
	Left map[string]string
	// Account is the column of a table that says of which account a row is. A kind has accountId.
	Account string
}

// What the file never has, whether or not there is any. The answer before the download says it,
// and the file itself.
const (
	NothingPersonal = "What is one person's own is not in this file."
	NoUploads       = "Uploaded files of websites and media are not in this file: those of a website are where it was built from, in its repository or folder, and media are in Branding."
	NoOtherAccounts = "Records of another account than the organization's own are not in this file."
)

// IsPersonal says whether this record is one person's own. Whoever writes a record of an app into
// a file for somebody else asks here first, and nowhere else.
func IsPersonal(kind string, _ map[string]any) bool { return memql.IsPersonal(kind) }

var (
	mu      sync.Mutex
	answers = map[string]Answer{}
)

// Register gives the answer of an app. Call it where the app registers its permissions.
func Register(app string, answer Answer) {
	mu.Lock()
	defer mu.Unlock()
	if _, twice := answers[app]; twice {
		panic(fmt.Sprintf("exporting.Register: %s has answered already", app))
	}
	answers[app] = answer
}

// Answers are those of every app of this program.
func Answers() map[string]Answer {
	mu.Lock()
	defer mu.Unlock()
	return maps.Clone(answers)
}
