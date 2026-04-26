package decompress_test

import (
	"os"
	"testing"

	"go.local/cfsread/internal/leakcheck"
)

func TestMain(m *testing.M) {
	os.Exit(leakcheck.Check(m))
}
