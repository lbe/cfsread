package decompress_test

import (
	"os"
	"testing"

	"github.com/lbe/cfsread/internal/leakcheck"
)

func TestMain(m *testing.M) {
	os.Exit(leakcheck.Check(m))
}
