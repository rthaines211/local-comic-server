package archive

import (
	"os"
	"testing"
)

// Clearing the cache waits its turn here: in the background it would still be
// reading the settings that the next test changes.
func TestMain(m *testing.M) {
	evictSoon = EvictCBRCache
	os.Exit(m.Run())
}
