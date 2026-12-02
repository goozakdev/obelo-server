package main

import "testing"

func TestBundledToolsPATH(t *testing.T) {
	const dir = `C:\obelo`
	existing := func(p string) bool { return p == dir+`\ffmpeg.exe` }
	none := func(string) bool { return false }

	tests := []struct {
		name    string
		path    string
		exists  func(string) bool
		want    string
		changed bool
	}{
		{"prepends", `C:\Windows;C:\bin`, existing, dir + `;C:\Windows;C:\bin`, true},
		{"empty PATH", ``, existing, dir, true},
		{"no ffmpeg beside exe", `C:\Windows`, none, `C:\Windows`, false},
		{"already first", dir + `;C:\Windows`, existing, dir + `;C:\Windows`, false},
		{"already only entry", dir, existing, dir, false},
		{"present but not first", `C:\Windows;` + dir, existing, dir + `;C:\Windows;` + dir, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := bundledToolsPATH(dir, tt.path, "ffmpeg.exe", ';', `\`, tt.exists)
			if got != tt.want || changed != tt.changed {
				t.Errorf("bundledToolsPATH = (%q, %v), want (%q, %v)", got, changed, tt.want, tt.changed)
			}
		})
	}
}

func TestBundledToolsPATHDarwin(t *testing.T) {
	const dir = "/opt/obelo"
	existing := func(p string) bool { return p == dir+"/ffmpeg" }
	none := func(string) bool { return false }

	tests := []struct {
		name    string
		path    string
		exists  func(string) bool
		want    string
		changed bool
	}{
		{"prepends", "/usr/bin:/bin", existing, dir + ":/usr/bin:/bin", true},
		{"empty PATH", "", existing, dir, true},
		{"no ffmpeg beside exe", "/usr/bin", none, "/usr/bin", false},
		{"already first", dir + ":/usr/bin", existing, dir + ":/usr/bin", false},
		{"present but not first", "/usr/bin:" + dir, existing, dir + ":/usr/bin:" + dir, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, changed := bundledToolsPATH(dir, tt.path, "ffmpeg", ':', "/", tt.exists)
			if got != tt.want || changed != tt.changed {
				t.Errorf("bundledToolsPATH = (%q, %v), want (%q, %v)", got, changed, tt.want, tt.changed)
			}
		})
	}
}
