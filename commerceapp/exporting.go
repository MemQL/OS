package commerce

import "github.com/MemQL/OS/internal/exporting"

func init() {
	exporting.Register("commerce", exporting.Answer{Nothing: "its figures come from the stores, which have them, and it stores no record"})
}
