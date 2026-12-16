package campaigns

import (
	"os"
	"testing"
	"time"
)

// TestSendSettingsComeFromTheEnvironment: each send setting is its variable
// when that is a positive integer, and its default otherwise: 30 sends a
// minute on this node, 3 attempts a step, 30 seconds a hand-over.
func TestSendSettingsComeFromTheEnvironment(t *testing.T) {
	const (
		rate     = "MEMQL_CAMPAIGNS_SEND_RATE_PER_MINUTE"
		attempts = "MEMQL_CAMPAIGNS_MAX_ATTEMPTS"
		timeout  = "MEMQL_CAMPAIGNS_SEND_TIMEOUT_SECONDS"
	)
	read := func() (int, int, time.Duration) {
		return sendRateFromEnv(), maxAttemptsFromEnv(), sendTimeoutFromEnv()
	}
	for _, name := range []string{rate, attempts, timeout} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	if r, a, d := read(); r != 30 || a != 3 || d != 30*time.Second {
		t.Errorf("unset, the settings are %d a minute, %d attempts, %s; want 30, 3, 30s", r, a, d)
	}
	t.Setenv(rate, "5")
	t.Setenv(attempts, "1")
	t.Setenv(timeout, "10")
	if r, a, d := read(); r != 5 || a != 1 || d != 10*time.Second {
		t.Errorf("set to 5, 1 and 10, the settings are %d a minute, %d attempts, %s", r, a, d)
	}
	for _, value := range []string{"0", "-1", "x"} {
		for _, name := range []string{rate, attempts, timeout} {
			t.Setenv(name, value)
		}
		if r, a, d := read(); r != 30 || a != 3 || d != 30*time.Second {
			t.Errorf("each set to %q, the settings are %d a minute, %d attempts, %s; want the defaults 30, 3, 30s", value, r, a, d)
		}
	}
}
