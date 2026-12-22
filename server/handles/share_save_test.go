package handles

import "testing"

func TestCheckShareSaveTargetPath(t *testing.T) {
	ok := []struct{ typ, path string }{
		{"quark", "/quark"},
		{"quark", "/quark/_marble-inbox"},
		{"115", "/115/MuseMedia/_Inbox"},
		{"115", "/115-ops/inbox"},
	}
	for _, tc := range ok {
		if err := checkShareSaveTargetPath(tc.typ, tc.path); err != nil {
			t.Errorf("checkShareSaveTargetPath(%q, %q) = %v, want nil", tc.typ, tc.path, err)
		}
	}
	bad := []struct{ typ, path string }{
		{"quark", "/115/MuseMedia/_Inbox"},
		{"115", "/quark/_marble-inbox"},
		{"quark", "/quarkx/inbox"},
		{"115", ""},
		{"other", "/quark/inbox"},
	}
	for _, tc := range bad {
		if err := checkShareSaveTargetPath(tc.typ, tc.path); err == nil {
			t.Errorf("checkShareSaveTargetPath(%q, %q) = nil, want error", tc.typ, tc.path)
		}
	}
}
