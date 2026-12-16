package utils

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPathParent(t *testing.T) {
	if p := PathParent("/"); p != "" {
		t.Errorf("'%s': expect '%s', but is '%s'", "/", "", p)
	}
	if p := PathParent(""); p != "" {
		t.Errorf("'%s': expect '%s', but is '%s'", "", "", p)
	}
	if p := PathParent(".."); p != "" {
		t.Errorf("'%s': expect '%s', but is '%s'", "..", "", p)
	}
	if p := PathParent("..."); p != "" {
		t.Errorf("'%s': expect '%s', but is '%s'", "...", "", p)
	}
	if p := PathParent("/a/b/c"); p != "a/b" {
		t.Errorf("'%s': expect '%s', but is '%s'", "/a/b/c", "a/b", p)
	}
	if p := PathParent("a/b/c"); p != "a/b" {
		t.Errorf("'%s': expect '%s', but is '%s'", "a/b/c", "a/b", p)
	}
	if p := PathParent("a/../../c"); p != "" {
		t.Errorf("'%s': expect '%s', but is '%s'", "a/../../c", "", p)
	}
	if p := PathParent("a/../../../c"); p != "" {
		t.Errorf("'%s': expect '%s', but is '%s'", "a/../../../c", "", p)
	}
	if p := PathParent("/a/b/c/"); p != "a/b" {
		t.Errorf("'%s': expect '%s', but is '%s'", "/a/b/c/", "a/b", p)
	}
	if p := PathParent("//a/b/c/"); p != "a/b" {
		t.Errorf("'%s': expect '%s', but is '%s'", "//a/b/c", "a/b", p)
	}
}

func TestCleanPathRemovesParentTraversal(t *testing.T) {
	for _, input := range []string{"..", "../..", "../../", "/../../"} {
		if got := CleanPath(input); got != "" {
			t.Errorf("CleanPath(%q) = %q, want empty", input, got)
		}
	}
	if got := CleanPath("../../safe/file"); got != "safe/file" {
		t.Errorf("CleanPath traversal result = %q", got)
	}
}

func TestCleanPathNormalizesBackslashTraversal(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: `files\..\..\..\Windows\Temp\evil.txt`, want: `Windows/Temp/evil.txt`},
		{input: `files/..\..\..\Windows\Temp\evil.txt`, want: `Windows/Temp/evil.txt`},
		{input: `files/users/bob/..\..\..\Windows\Temp\x`, want: `Windows/Temp/x`},
		{input: `files/users/bob/..\foo`, want: `files/users/foo`},
		{input: `a\b\c`, want: `a/b/c`},
		{input: `a/b\../c`, want: `a/c`},
		{input: `..\..\Windows\Temp\victim.txt`, want: `Windows/Temp/victim.txt`},
		{input: `C:\Windows\Temp\x`, want: windowsColonPath(`C:/Windows/Temp/x`)},
		{input: `C:/Windows/Temp/x`, want: windowsColonPath(`C:/Windows/Temp/x`)},
		{input: `files/C:\Windows\Temp\x`, want: windowsColonPath(`files/C:/Windows/Temp/x`)},
		{input: `C:foo`, want: windowsColonPath(`C:foo`)},
	}
	for _, tt := range tests {
		if got := CleanPath(tt.input); got != tt.want {
			t.Errorf("CleanPath(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func windowsColonPath(slashPath string) string {
	if runtime.GOOS == "windows" {
		return strings.ReplaceAll(slashPath, ":", "")
	}
	return slashPath
}

func TestCleanPathResultCannotLexicallyEscape(t *testing.T) {
	root := filepath.FromSlash("/drive/root")
	inputs := []string{
		`files/users/bob/..\..\..\Windows\Temp\evil.txt`,
		`../outside/evil.txt`,
		`C:\Windows\Temp\x`,
		`files/C:\Windows\Temp\x`,
		`..\..\..\..\Windows\Temp\victim.txt`,
		``,
		`a/b/c`,
	}
	for _, input := range inputs {
		cleaned := CleanPath(input)
		if strings.Contains(cleaned, `\`) {
			t.Errorf("CleanPath(%q) still contains backslash: %q", input, cleaned)
		}
		resolved := filepath.Join(root, filepath.FromSlash(cleaned))
		rel, e := filepath.Rel(root, resolved)
		if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			t.Errorf("CleanPath(%q)=%q joined to %q, escapes %q", input, cleaned, resolved, root)
		}
	}
}

func TestPathParentTree(t *testing.T) {
	path := "a/b/c"

	r := PathParentTree(path)
	if r[3] != "" || r[2] != "a" || r[1] != "a/b" || r[0] != "a/b/c" {
		t.Errorf("'%s': expect '%v', but is '%v'", path, []string{"a/b/c", "a/b", "a"}, r)
	}
}

func TestIsPathParent(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		parent string
		want   bool
	}{
		{name: "direct child", path: "drive/dir/file", parent: "drive/dir", want: true},
		{name: "deep child", path: "drive/dir/sub/file", parent: "drive/dir", want: true},
		{name: "same path", path: "drive/dir", parent: "drive/dir", want: false},
		{name: "segment prefix only", path: "drive/directory/file", parent: "drive/dir", want: false},
		{name: "sibling", path: "drive/other", parent: "drive/dir", want: false},
		{name: "virtual root", path: "drive", parent: "", want: true},
		{name: "cleaned virtual path", path: "/drive/dir/sub/", parent: "drive/dir", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsPathParent(tt.path, tt.parent); got != tt.want {
				t.Fatalf("IsPathParent(%q, %q)=%v, want %v", tt.path, tt.parent, got, tt.want)
			}
		})
	}
}

func TestPathsOverlap(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"/disk/a/", "disk/a", true},
		{"disk/a", "disk/a/b/c", true},
		{"", "disk/a", true},
		{"disk/a", "disk/ab", false},
		{"disk/a", "disk/b", false},
	} {
		if PathsOverlap(tc.a, tc.b) != tc.want || PathsOverlap(tc.b, tc.a) != tc.want {
			t.Errorf("expected overlap of %q and %q in both directions to be %v", tc.a, tc.b, tc.want)
		}
	}
}

func TestTimeTick(t *testing.T) {
	n := 0
	stop := TimeTick(func() {
		n++
	}, 90*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	if n != 3 {
		t.Errorf("expect n=%d, but it's %d", 3, n)
	}
	stop()
	time.Sleep(100 * time.Millisecond)
	if n != 3 {
		t.Errorf("expect n=%d, but it's %d", 3, n)
	}
}

func TestFormatBytes(t *testing.T) {
	if v := FormatBytes(12318263771, 0); v != "11 G" {
		t.Errorf("expect %s, but it's %s", "11 G", v)
	}
	if v := FormatBytes(12318263771, 1); v != "11.5 G" {
		t.Errorf("expect %s, but it's %s", "11.5 G", v)
	}
	if v := FormatBytes(12318263771, 2); v != "11.47 G" {
		t.Errorf("expect %s, but it's %s", "11.47 G", v)
	}
	if v := FormatBytes(2251799813685248, 2); v != "2048.00 T" {
		t.Errorf("expect %s, but it's %s", "2048.00 T", v)
	}
}

func TestBuildURL(t *testing.T) {
	if v := BuildURL("/a/{}/d/{}", "b/c", "e"); v != "/a/b/c/d/e" {
		t.Errorf("expect '%s', but it's '%s'", "/a/b/c/d/e", v)
	}
	if v := BuildURL("/a/{}/d/{}", "b/c"); v != "/a/b/c/d/{}" {
		t.Errorf("expect '%s', but it's '%s'", "/a/b/c/d/{}", v)
	}
	if v := BuildURL("/a/{}/d/{}", "b/c", "e", "F"); v != "/a/b/c/d/e" {
		t.Errorf("expect '%s', but it's '%s'", "/a/b/c/d/e", v)
	}
	if v := BuildURL("/a/{}/d", "b/c"); v != "/a/b/c/d" {
		t.Errorf("expect '%s', but it's '%s'", "/a/b/c/d", v)
	}
	if v := BuildURL("", "b/c"); v != "" {
		t.Errorf("expect '%s', but it's '%s'", "", v)
	}
	if v := BuildURL("/a/{}/d/{}", "b/你好", "世界"); v != "/a/b/%E4%BD%A0%E5%A5%BD/d/%E4%B8%96%E7%95%8C" {
		t.Errorf("expect '%s', but it's '%s'", "/a/%E4%BD%A0%E5%A5%BD/d/%E4%B8%96%E7%95%8C", v)
	}
}

func TestPositiveOr(t *testing.T) {
	if got := PositiveOr(3, 9); got != 3 {
		t.Fatalf("PositiveOr(3, 9) = %d, want 3", got)
	}
	if got := PositiveOr(0, 9); got != 9 {
		t.Fatalf("PositiveOr(0, 9) = %d, want 9", got)
	}
	if got := PositiveOr(-2, 9); got != 9 {
		t.Fatalf("PositiveOr(-2, 9) = %d, want 9", got)
	}
	if got := PositiveOr(2*time.Second, time.Hour); got != 2*time.Second {
		t.Fatalf("PositiveOr duration kept = %s", got)
	}
	if got := PositiveOr(time.Duration(0), time.Hour); got != time.Hour {
		t.Fatalf("PositiveOr duration fallback = %s", got)
	}
}
