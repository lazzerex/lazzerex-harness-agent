package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolvePathAllowsNormalPaths(t *testing.T) {
	root := t.TempDir()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("eval root: %v", err)
	}

	existing := filepath.Join(root, "main.py")
	if err := os.WriteFile(existing, []byte("print(1)\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	got, err := ResolvePath(root, "main.py")
	if err != nil {
		t.Fatalf("resolve main.py: %v", err)
	}
	if got != filepath.Join(realRoot, "main.py") {
		t.Fatalf("got %q, want %q", got, filepath.Join(realRoot, "main.py"))
	}

	gotDot, err := ResolvePath(root, ".")
	if err != nil {
		t.Fatalf("resolve dot: %v", err)
	}
	if gotDot != realRoot {
		t.Fatalf("got %q, want %q", gotDot, realRoot)
	}

	gotNew, err := ResolvePath(root, "sub/dir/new.txt")
	if err != nil {
		t.Fatalf("resolve nested new file: %v", err)
	}
	if gotNew != filepath.Join(realRoot, "sub", "dir", "new.txt") {
		t.Fatalf("got %q, want %q", gotNew, filepath.Join(realRoot, "sub", "dir", "new.txt"))
	}
}

func TestResolvePathRejectsEscapesAndForbiddenPaths(t *testing.T) {
	root := t.TempDir()
	absFile := filepath.Join(t.TempDir(), "secret.txt")

	cases := []struct {
		name string
		path string
	}{
		{"empty", ""},
		{"parent escape", "../x"},
		{"nested parent escape", "a/../../x"},
		{"absolute path", absFile},
		{"git config", ".git/config"},
		{"git dir", ".git"},
		{"nested git", "sub/.git/HEAD"},
		{"dotenv", ".env"},
		{"dotenv local", ".env.local"},
		{"nested dotenv", "sub/.env.production"},
		{"nul byte", "foo\x00bar"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ResolvePath(root, tc.path); err == nil {
				t.Fatalf("expected error for %q, got %q", tc.path, got)
			}
		})
	}
}

func TestResolvePathRejectsSymlinkEscapes(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	outsideFile := filepath.Join(outside, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	fileLink := filepath.Join(root, "escape_file")
	if err := os.Symlink(outsideFile, fileLink); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	if got, err := ResolvePath(root, "escape_file"); err == nil {
		t.Fatalf("expected error for symlink pointing outside, got %q", got)
	}

	dirLink := filepath.Join(root, "escape_dir")
	if err := os.Symlink(outside, dirLink); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if got, err := ResolvePath(root, "escape_dir/new.txt"); err == nil {
		t.Fatalf("expected error for new file under escaping dir symlink, got %q", got)
	}

	danglingLink := filepath.Join(root, "dangling")
	if err := os.Symlink(filepath.Join(outside, "missing.txt"), danglingLink); err != nil {
		t.Fatalf("symlink dangling: %v", err)
	}
	if got, err := ResolvePath(root, "dangling"); err == nil {
		t.Fatalf("expected error for dangling symlink, got %q", got)
	}
}

func TestResolvePathRejectsSymlinkToForbiddenFile(t *testing.T) {
	root := t.TempDir()
	envFile := filepath.Join(root, ".env")
	if err := os.WriteFile(envFile, []byte("SECRET=1"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	link := filepath.Join(root, "innocent.txt")
	if err := os.Symlink(envFile, link); err != nil {
		t.Fatalf("symlink .env: %v", err)
	}

	if got, err := ResolvePath(root, "innocent.txt"); err == nil {
		t.Fatalf("expected error for symlink to .env, got %q", got)
	}
}

func BenchmarkResolvePath(b *testing.B) {
	root := b.TempDir()
	nested := filepath.Join(root, "src", "pkg")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "main.go"), []byte("package main\n"), 0o644); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := ResolvePath(root, "src/pkg/main.go"); err != nil {
			b.Fatal(err)
		}
	}
}
