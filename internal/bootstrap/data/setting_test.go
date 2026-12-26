package data

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestEmbySecurityDefaults(t *testing.T) {
	old := conf.Conf
	conf.Conf = conf.DefaultConfig(t.TempDir())
	t.Cleanup(func() { conf.Conf = old })
	want := map[string]string{conf.MediaEmbyHidePublicUsers: "true", conf.MediaEmbyRequireImageTag: "false"}
	for _, item := range InitialSettings() {
		value, ok := want[item.Key]
		if !ok {
			continue
		}
		if item.Value != value || item.Type != conf.TypeBool || item.Flag != model.PRIVATE || item.Group != model.MEDIA {
			t.Errorf("%s should be a private media boolean defaulting to %s", item.Key, value)
		}
		delete(want, item.Key)
	}
	if len(want) != 0 {
		t.Errorf("missing defaults: %v", want)
	}
}
