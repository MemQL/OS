package commerce_test

// Whose websites and stores a report is of. It is linked from outside the
// package: deployables reads the paid orders here, so this package's own tests
// cannot import it.
import _ "github.com/MemQL/OS/deployables"
