package updatecheck

import (
	"path/filepath"
	"testing"
)

func TestCheckWithoutSourcesReturnsError(t *testing.T) {
	for name, sources := range map[string][]string{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			checker := New(sources, filepath.Join(t.TempDir(), "update_state.json"))
			res, err := checker.Check(t.Context(), "v1.0.0", "20261106100000")
			if err == nil || res != nil {
				t.Errorf("没有更新源时应返回 nil 和错误，得到 %+v, %v", res, err)
			}
			if cached := checker.Result(); cached != nil {
				t.Errorf("检测失败后不应缓存结果，得到 %+v", cached)
			}
		})
	}
}
