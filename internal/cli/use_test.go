package cli

import (
	"reflect"
	"testing"

	"gitee.com/zhoushouyi/dvm/internal/runtime"
)

func TestParseUseArgs_OneArg(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantT   string
		wantV   string
		wantErr bool
	}{
		{"tool@version single @", []string{"jdk@21"}, "jdk", "21", false},
		{"tool@version full semver", []string{"jdk@21.0.10"}, "jdk", "21.0.10", false},
		{"python @ 3.12.4", []string{"python@3.12.4"}, "python", "3.12.4", false},
		{"missing @", []string{"jdk21"}, "", "", true},
		{"empty tool", []string{"@21"}, "", "", true},
		{"empty version", []string{"jdk@"}, "", "", true},
		{"empty arg", []string{""}, "", "", true},
		{"path sep in tool", []string{"jdk/../../etc@21"}, "", "", true},
		{"path sep in version", []string{"jdk@21/../evil"}, "", "", true},
		{"double @ rejected by selector", []string{"jdk@21@foo"}, "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool, version, err := parseUseArgs(tc.args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseUseArgs err=%v, wantErr=%v", err, tc.wantErr)
			}
			if err == nil {
				if tool != tc.wantT || version != tc.wantV {
					t.Errorf("parseUseArgs = %q,%q, want %q,%q", tool, version, tc.wantT, tc.wantV)
				}
			}
		})
	}
}

func TestParseUseArgs_TwoArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		wantT   string
		wantV   string
		wantErr bool
	}{
		{"simple two args", []string{"jdk", "21"}, "jdk", "21", false},
		{"full semver two args", []string{"jdk", "21.0.10"}, "jdk", "21.0.10", false},
		{"two args with prerelease", []string{"node", "22.0.0-rc1"}, "node", "22.0.0-rc1", false},
		{"@ in tool rejected", []string{"jdk@bad", "21"}, "", "", true},
		{"@ in version rejected", []string{"jdk", "21@x"}, "", "", true},
		{"empty tool", []string{"", "21"}, "", "", true},
		{"empty version", []string{"jdk", ""}, "", "", true},
		{"path sep in tool", []string{"jdk/..", "21"}, "", "", true},
		{"path sep in version backslash", []string{"jdk", "21\\.."}, "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool, version, err := parseUseArgs(tc.args)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseUseArgs err=%v, wantErr=%v", err, tc.wantErr)
			}
			if err == nil {
				if tool != tc.wantT || version != tc.wantV {
					t.Errorf("parseUseArgs = %q,%q, want %q,%q", tool, version, tc.wantT, tc.wantV)
				}
			}
		})
	}
}

func TestParseUseArgs_WrongArgCount(t *testing.T) {
	// 0 args 应返回错误而不是 panic
	if _, _, err := parseUseArgs([]string{}); err == nil {
		t.Error("0 args 期望错误")
	}
	// 3 args 应返回错误
	if _, _, err := parseUseArgs([]string{"jdk", "21", "x"}); err == nil {
		t.Error("3 args 期望错误")
	}
}

func TestPrefixMatch(t *testing.T) {
	list := []runtime.Runtime{
		{Tool: "jdk", Version: "17.0.8"},
		{Tool: "jdk", Version: "17.0.10"},
		{Tool: "jdk", Version: "21"},
		{Tool: "jdk", Version: "21.0.10"},
		{Tool: "jdk", Version: "21.0.11"},
		{Tool: "jdk", Version: "22-ea"},
	}
	cases := []struct {
		name   string
		prefix string
		want   []string
	}{
		{"exact 21", "21", []string{"21", "21.0.10", "21.0.11"}},
		{"exact 17.0.8", "17.0.8", []string{"17.0.8"}},
		{"prefix 22-ea exact", "22-ea", []string{"22-ea"}},
		{"prefix 17 matches both 17.x", "17", []string{"17.0.8", "17.0.10"}},
		{"no match", "8", nil},
		{"empty prefix", "", nil},
		{"prefix 21.0.10 exact", "21.0.10", []string{"21.0.10"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := prefixMatch(list, tc.prefix)
			if tc.want == nil {
				if len(got) != 0 {
					t.Errorf("prefixMatch(%q)=%v, want empty", tc.prefix, got)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("prefixMatch(%q)=%v, want %v", tc.prefix, got, tc.want)
			}
		})
	}
}
