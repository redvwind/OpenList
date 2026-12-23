package handles

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
)

func TestCheckShareSaveTargetPath(t *testing.T) {
	setupEmbySecurityTest(t)
	setEmbySecuritySetting(conf.Media115OpsMount, "/115-ops")

	ok := []struct{ typ, path string }{
		{"quark", "/quark"},
		{"quark", "/quark/_inbox"},
		{"115", "/115/_Inbox"},
		{"115", "/115-ops/inbox"},
	}
	for _, tc := range ok {
		if err := checkShareSaveTargetPath(tc.typ, tc.path); err != nil {
			t.Errorf("checkShareSaveTargetPath(%q, %q) = %v, want nil", tc.typ, tc.path, err)
		}
	}
	bad := []struct{ typ, path string }{
		{"quark", "/115/_Inbox"},
		{"115", "/quark/_inbox"},
		{"quark", "/quarkx/inbox"},
		{"115", ""},
		{"other", "/quark/inbox"},
	}
	for _, tc := range bad {
		if err := checkShareSaveTargetPath(tc.typ, tc.path); err == nil {
			t.Errorf("checkShareSaveTargetPath(%q, %q) = nil, want error", tc.typ, tc.path)
		}
	}

	// 自定义 115 ops 挂载路径
	setEmbySecuritySetting(conf.Media115OpsMount, "/115-cookie")
	if err := checkShareSaveTargetPath("115", "/115-cookie/inbox"); err != nil {
		t.Errorf("custom ops mount rejected: %v", err)
	}
	if err := checkShareSaveTargetPath("115", "/115-ops/inbox"); err == nil {
		t.Errorf("old ops mount should be rejected after custom mount configured")
	}
}
