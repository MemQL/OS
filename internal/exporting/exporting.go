// Package exporting is where each app by license says what the Owner gets of its records in a
// file. Every kind and every table has a line, and so has every field and every column of one
// that is in: it is in, or it is left out and says why. Only what a line names gets into the file.
package exporting

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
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
	// Whole is each field of In that is an object, or a list or a text with objects in it, and why
	// the Owner gets it as it is. What has the name of a secret or of something internal (Hidden) is
	// taken out of it, and contents.json names it.
	Whole map[string]string
	// Account is the column of a table that says of which account a row is. A kind has accountId.
	Account string
}

// What the file never has, whether or not there is any. The answer before the download says it,
// and the file itself.
const (
	NothingPersonal = "What is one person's own is not in this file."
	NoUploads       = "Uploaded files of websites and media are not in this file: those of a website are where it was built from, in its repository or folder, and media are in Branding."
	NoOtherAccounts = "Records of another account than the organization's own are not in this file; those that name no account are in it, and contents.json counts them."
)

// Internal are the fields that say how the instance keeps or makes something, and why none of them
// is a field of a record in the file. Inside an object the ordinary words can mean anything, and stay.
var Internal = map[string]string{
	"bundleRef":           whereItIs,
	"candidateRef":        whereItIs,
	"candidateArtifactId": whereItIs,
	"snapshotArtifactId":  whereItIs,
	"archive":             whereItIs,
	"image":               "the program that built",
	"nodeId":              "the program that built",
	"builtOn":             "the program that built",
	"writer":              "the program that counted",
	"heartbeatAt":         "a sign of life while it was built",
}

var ordinary = []string{"archive", "image", "writer"}

const whereItIs = "where the instance keeps it"

var namesASecret = regexp.MustCompile(`(?i:token|secret|digest|hash|passw|passcode|credential|fingerprint)|[kK][eE][yY][sS]?(?:$|[^a-z])`)

// Hidden says whether what is inside a record under this name is not written.
func Hidden(name string) bool {
	return Internal[name] != "" && !slices.Contains(ordinary, name) || namesASecret.MatchString(name)
}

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
