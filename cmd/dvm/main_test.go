package main

import "testing"

func TestCleanProgName(t *testing.T) {
	cases := []struct {
		name string
		arg0 string
		want string
	}{
		{"lowercase windows exe", `C:\tools\dvm.exe`, "dvm"},
		{"uppercase windows exe", `C:\tools\DVM.EXE`, "dvm"},
		{"mixed case windows exe", `C:\tools\DvM.Exe`, "dvm"},
		{"no ext unix style", `/usr/local/bin/dvm`, "dvm"},
		{"no ext uppercase unix", `/usr/local/bin/DVM`, "dvm"},
		{"other exe should keep its own name", `C:\tools\java.exe`, "java"},
		{"other exe uppercase", `C:\tools\JAVA.EXE`, "java"},
		{"basename only dvm.exe", "dvm.exe", "dvm"},
		{"basename only DVM", "DVM", "dvm"},
		{"other bin with mixed case", "Node.EXE", "node"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cleanProgName(tc.arg0)
			if got != tc.want {
				t.Errorf("cleanProgName(%q) = %q, want %q", tc.arg0, got, tc.want)
			}
		})
	}
}
