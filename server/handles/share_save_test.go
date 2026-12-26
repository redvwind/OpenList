package handles

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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

func TestReadShareProof(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		status               int
		interval, body, want string
	}{
		{"valid", 206, "bytes 2-4/6", "abc", "a9993e364706816aba3e25717850c26c9cd0d89d"},
		{"ignored", 200, "", "abcdef", ""},
		{"error", 403, "", "err", ""},
		{"wrong interval", 206, "bytes 1-3/6", "abc", ""},
		{"short", 206, "bytes 2-4/6", "ab", ""},
		{"long", 206, "bytes 2-4/6", "abcd", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mediaSetTransport(t, mediaTestTransport(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if r.Header.Get("Range") != "bytes=2-4" {
					t.Error("wrong range")
				}
				w.Header().Set("Content-Range", tc.interval)
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
				return w.Result(), nil
			}))
			got, err := readShareProof(context.Background(), "https://example.invalid", "2-4")
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("proof=%q err=%v", got, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mediaSetTransport(t, mediaTestTransport(func(r *http.Request) (*http.Response, error) {
		cancel()
		if r.Context().Err() == nil {
			t.Fatal("request did not inherit cancellation")
		}
		return nil, r.Context().Err()
	}))
	if proof, err := readShareProof(ctx, "https://example.invalid", "2-4"); proof != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("proof=%q err=%v", proof, err)
	}
}
