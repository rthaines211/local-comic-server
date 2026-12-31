package archive

import (
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/rthaines211/gutter-server/internal/damage"
)

// The code that unpacks RAR and 7-Zip is C, where a mistake ends the server or
// reads what it shouldn't. LCS_DAMAGE_FOR and LCS_DAMAGE_SEED are as in
// TestDamagedComicsAndRequests; go test -asan finds what doesn't end it, too.
func TestDamagedArchives(t *testing.T) {
	lasts, seed := 2*time.Second, uint64(time.Now().UnixNano())
	if d, err := time.ParseDuration(os.Getenv("LCS_DAMAGE_FOR")); err == nil {
		lasts = d
	}
	if n, err := strconv.ParseUint(os.Getenv("LCS_DAMAGE_SEED"), 10, 64); err == nil {
		seed = n
	}
	t.Logf("LCS_DAMAGE_SEED=%d", seed)
	r := rand.New(rand.NewPCG(seed, 6))
	var whole [][]byte
	for _, kind := range []string{"cbr", "cb7", "cbt"} {
		files, _ := filepath.Glob("testdata/*." + kind)
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			whole = append(whole, data)
		}
	}
	path := filepath.Join(t.TempDir(), "odd.cbr")
	n, opened := 0, 0
	for end := time.Now().Add(lasts); n < 20 || time.Now().Before(end); n++ {
		data := damage.Do(r, whole[r.IntN(len(whole))], whole[r.IntN(len(whole))])
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("LCS_DAMAGE_KEEP") != "" { // the one that ended it is left here
			os.WriteFile(os.Getenv("LCS_DAMAGE_KEEP"), data, 0o600)
		}
		Inspect(path)
		ListContents(path)
		ReadDetails(path)
		rd, err := Open(path)
		if err != nil {
			continue
		}
		opened++
		for p := range rd.PageCount() {
			if rc, _, err := rd.PageAt(p); err == nil {
				io.Copy(io.Discard, rc)
				rc.Close()
			}
		}
		rd.Close()
	}
	t.Logf("%d damaged archives, %d of them opened", n, opened)
}
