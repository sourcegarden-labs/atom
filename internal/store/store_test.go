package store

import (
	"os"
	"path/filepath"
	"testing"
)

func w(t *testing.T, root, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
	if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFreezeIsContentAddressedAndImmutable(t *testing.T) {
	src, s := t.TempDir(), Store{Dir: t.TempDir()}
	w(t, src, "a.txt", "one")
	v1, _, err := s.Freeze(src)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := Version(src); v != v1 {
		t.Fatal("Version and Freeze disagree")
	}
	if v, _, err := s.Freeze(src); err != nil || v != v1 {
		t.Fatalf("freezing the same content again: %v %v", v, err)
	}
	w(t, src, "a.txt", "two")
	v2, _, _ := s.Freeze(src)
	if v1 == v2 {
		t.Fatal("changed content, same version")
	}
	out := t.TempDir()
	if err := s.Materialize(v1, out); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "a.txt")); string(b) != "one" {
		t.Fatalf("old version changed: %q", b)
	}
}

func TestIgnore(t *testing.T) {
	src := t.TempDir()
	w(t, src, ".gitignore", "# build output\n*.log\nbuild/\n/top.txt\n!keep.log\n")
	w(t, src, "sub/.gitignore", "local.txt\n")
	for _, p := range []string{"a.go", "x.log", "keep.log", "build/out.bin", "top.txt", "sub/top.txt",
		"sub/local.txt", "sub/deep/local.txt", "local.txt", ".atom/task", ".git/HEAD", "node/x.log"} {
		w(t, src, p, p)
	}
	_, m, err := Store{}.Freeze(src)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range m.Entries {
		got[e.Path] = true
	}
	want := map[string]bool{".gitignore": true, "a.go": true, "keep.log": true, "sub/.gitignore": true,
		"sub/top.txt": true, "local.txt": true}
	for p := range want {
		if !got[p] {
			t.Errorf("%s should be in the snapshot", p)
		}
	}
	for p := range got {
		if !want[p] {
			t.Errorf("%s should be ignored", p)
		}
	}
}
