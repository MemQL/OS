package shopper

// ResetForTest clears the registry, for tests that need it empty.
func ResetForTest() {
	mu.Lock()
	defer mu.Unlock()
	forms = map[string]Form{}
	reads = map[string]Read{}
}
