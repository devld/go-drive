package pack

import "testing"

func TestSelectionKeyIncludesNameAndAllPaths(t *testing.T) {
	selection := New("", []string{"Video", "Images", "a.txt"})
	if selection.Key() == New("", []string{"Images", "Video", "a.txt"}).Key() {
		t.Fatal("different download names share a cache key")
	}
	if selection.Key() == New("", []string{"Video", "Images", "b.txt"}).Key() {
		t.Fatal("different contents share a cache key")
	}
	if New("drive/docs", []string{"a", "b"}).Key() != New("drive/docs", []string{"b", "a", "a"}).Key() {
		t.Fatal("equivalent folder selections have different cache keys")
	}
}
