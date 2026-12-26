package bootstrap

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
)

func TestMigrationVersion(t *testing.T) {
	original := conf.Version
	t.Cleanup(func() { conf.Version = original })
	for version, want := range map[string]string{
		"v0.1.0": "v4.2.10",
		"v0.2.0": "v4.2.10",
		"v4.1.9": "v4.1.9",
		"dev":    "dev",
	} {
		conf.Version = version
		if got := migrationVersion(); got != want {
			t.Errorf("migration version for %q = %q, want %q", version, got, want)
		}
	}
}
