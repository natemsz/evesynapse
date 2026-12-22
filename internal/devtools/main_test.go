package devtools

import (
	"os"
	"testing"

	"evesynapse/internal/pgtest"
)

func TestMain(m *testing.M) { os.Exit(pgtest.TestMain(m)) }
