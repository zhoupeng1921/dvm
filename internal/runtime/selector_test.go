package runtime

import (
	"testing"
)

func TestSelector_ParseValid(t *testing.T) {
	cases := []struct {
		spec    string
		tool    string
		version string
	}{
		{"jdk@21", "jdk", "21"},
		{"python@3.12", "python", "3.12"},
		{"go@1.22.0", "go", "1.22.0"},
		{"node@lts", "node", "lts"},
	}
	s := NewSelector()
	for _, tc := range cases {
		t.Run(tc.spec, func(t *testing.T) {
			tool, version, err := s.Parse(tc.spec)
			if err != nil {
				t.Fatalf("Parse(%q) 错误: %v", tc.spec, err)
			}
			if tool != tc.tool {
				t.Errorf("tool = %q, want %q", tool, tc.tool)
			}
			if version != tc.version {
				t.Errorf("version = %q, want %q", version, tc.version)
			}
		})
	}
}

func TestSelector_ParseInvalid(t *testing.T) {
	cases := []struct {
		name string
		spec string
	}{
		{"empty", ""},
		{"no_at", "jdk21"},
		{"empty_tool", "@21"},
		{"empty_version", "jdk@"},
		{"path_injection_slash", "jd/k@21"},
		{"path_injection_backslash", `jdk\@21`},
		{"multiple_at", "jdk@@21"},
	}
	s := NewSelector()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := s.Parse(tc.spec)
			if err == nil {
				t.Errorf("Parse(%q) 期望错误，但返回 nil", tc.spec)
			}
		})
	}
}
